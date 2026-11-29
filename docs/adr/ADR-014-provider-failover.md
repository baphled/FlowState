---
id: adr-provider-failover
title: ADR - Provider Failover
type: adr
status: proposed
adr_group: Go CLI
created: 2026-11-28
modified: 2026-11-28T14:00
deciders:
  - Engineering Team
consulted:
  - Architecture Review Board
informed:
  - FlowState Contributors
tags:
  - type/adr
  - project/flowstate
  - topic/architecture
  - topic/adr
  - topic/providers
  - topic/reliability
  - flowstate/cli
  - flowstate/adr
  - timeline/november-2026
aliases:
  - Provider Failover
  - Provider Fallback
---

# ADR - Provider Failover

## Status

**Proposed** — 2026-11-28. Decision only: no code changes with this ADR. Code facts were read in the
`docs/adr-provider-failover` worktree on base `c5a38581` (`origin/next`; later heads differ in docs only) and re-cited
by
grep. Pi facts come from Pi's
installed documentation (`docs/settings.md`, `docs/json.md`, `docs/virtual-models.md`, `docs/extensions.md`,
`docs/custom-provider.md`, `docs/mcp.md`, `docs/rpc-commands.md`) and from the owner's own working router
(`~/.pi/agent/extensions/model-router.ts`, `router.json`, `router-health.json`), which is read as code, not as
documentation. Claude Code and OpenCode have no documentation available in this environment: every claim about them
is marked *recalled* and is a pointer, not evidence. Priority 8 of the owner's progress review: "provider failover".

## Context

A FlowState run talks to exactly one provider, chosen once. `cmd/flowstate/sessionrun.go:306` resolves
`providerResolver(sess.Provider)` and hands one `provider.Streamer` to the loop;
`cmd/flowstate/swarmexecute.go:160` and `cmd/flowstate/serverun.go:92` do the same for a swarm and for the HTTP run
endpoint.
`session compact` (`cmd/flowstate/sessioncompact.go:44`) is a second, manual resolution point. Every child session of
a run shares that
streamer (`delegate.go:339` passes `req.Streamer`); a child's profile may change the **model** (`delegate.go:140`,
`agent.InheritModel`) but never the provider. The registry knows two names, `zai`/`z.ai` and `anthropic`
(`registry.go:Resolve`).

What happens when a provider fails today:

- The adapters never retry. `zai.APIError` says so ("the adapter never retries", `internal/provider/zai/types.go`),
  and `ErrUnauthorized` exists "so callers can branch without string matching" (`zai.go:33`). `zai.APIError` and
  `anthropic.APIError` carry the HTTP status; neither carries `Retry-After`; there is no shared typed error.
- The loop treats the first `ev.Err` of a turn as terminal: `runExecTurn` (`execloop.go:233-244`) calls
  `failExecTurn`, which appends a terminal `provider.error`, marks the session `failed`, and returns an error that
  wraps `ErrProvider` (code `provider_error`, exit 3; `errors.go:48`, `errors.go:122`).
- A run **without a tool surface** (`hasToolSurface`, `sessionrun.go:471`) never enters the loop: `runTurnOrLoop`
  (`sessionrun.go:428`) calls `app.TurnWithOptions` (`internal/app/turn.go:72`), a **second stream consumer** with its
  own `consumeStreamEvent` and `recordProviderFailure`, one provider request per turn, and a budget that counts streamed
  delta bytes (`turn.go:215`), not loop reservations. Every statement below about "the loop" is made for both paths.
- The only retry that exists is compaction on a context overflow (`ErrContextOverflow`, ADR-010 D10), and the
  `output_truncated` retry with a doubled cap. Neither is a provider switch.
- Streamed text is **recorded as it arrives**: `runExecTurn` appends an `assistant.delta` event for every text event
  (`execloop.go:245`) and the `assistant.message` only when the stream ends (`execloop.go:251`). The turn is not
  recorded, but its deltas are. This matters for D5.
- The session records `provider` and `model` at creation and the composition hash pins them (`config.go:300-345`,
  ADR-005). Resume resolves the provider from `sess.Provider` again (`sessionrun.go:306`).

The user's own tooling shows what a working design looks like. Pi, with the owner's router extension, runs a daily
multi-provider setup (Anthropic subscription, z.ai, GitHub Copilot, local Ollama) that survives 429s and quota
windows. FlowState's own Anthropic OAuth route is the hard constraint on any design (ADR-008): it runs only the user's
unmodified `claude` binary and **refuses tools** (`ErrUnsupportedTools`, `anthropic/request.go:130,135`).

What the other harnesses do:

- **Pi** (documentation, read):
  - Retry on the *same* model is a setting group: `retry.enabled` (default `true`), `retry.maxRetries` (`3`),
    `retry.baseDelayMs` (`2000`), `retry.maxAgentDelayMs` (`60000`); `retry.provider.maxRetries` defaults to `0`
    and the docs say: "Keep `retry.provider.maxRetries` at `0` unless provider-level retries are required. Provider
    retries can delay Pi from handling quota and usage-limit errors itself." (`docs/settings.md`). The RPC doc
    describes the retry as "automatic retry on transient errors (overloaded, rate limit, 5xx)"
    (`docs/rpc-commands.md`, `set_auto_retry`).
  - Retries are observable events: `auto_retry_start {attempt, maxAttempts, delayMs, errorMessage}` and
    `auto_retry_end {success, attempt | finalError}` (`docs/json.md`).
  - The hook `after_provider_response` carries `event.status` and `event.headers["retry-after"]`, fired "before its
    stream body is consumed" (`docs/extensions.md`).
  - Switching **model** on a retry is the job of a *virtual model* route: the route request has a `reason`
    (`user`, `continuation`, `retry`, ...); for `retry` it carries `failed` (model, thinking level, and the failed
    assistant message with `stopReason` and `errorMessage`). The docs: "Returning `previous` for `continuation` and
    `failed` for `retry` keeps prompt caches and thinking signatures valid. Switching models between turns is allowed
    but loses the prompt cache. A retry can also switch to another model, for example when
    `failed.message.errorMessage` reports that a provider is overloaded or the context overflowed."
    (`docs/virtual-models.md`). Pi core does not ship a fallback chain; the chain is user configuration.
  - Overflow is separate: "Do not rewrite rate limits or transient provider failures as context overflow. Those
    failures use Pi's normal retry behavior instead." (`docs/custom-provider.md`).
  - Retrying what may have side effects is refused: for MCP, resource reads are "retried once after a transient HTTP
    error (408, 429, or 5xx). Tool calls are not retried because the server may already have performed them."
    (`docs/mcp.md`).
- **The owner's router** (`model-router.ts`, 385 lines, read in full) is the design to learn from; its behaviour is
  in the section "What Pi's router does that this ADR adopts and what it does not".
- **Claude Code** (*recalled*, no documentation here): retries the same model on 429/5xx/overload with exponential
  backoff and a bounded attempt count, shows a retrying status, and supports a configured fallback model for
  overload; it is a single-provider client.
- **OpenCode** (*recalled*, no documentation here): provider and model are per-agent configuration; a run is bound to
  one provider; retry of transient errors with backoff exists; there is no chain across providers.

## Decision

The owner's direction is to map closely to the best systems and not to invent: **config is king**, so every
behaviour below is a config key with a default, and a run with none of the keys behaves exactly as today.

### The unit: an ordered chain from explicit config

A run has an ordered **chain** of candidates, each a `(provider, model)` pair written `provider/model` (split at the
first `/`, as `router.json` writes `anthropic/claude-sonnet-5-5`). Candidate 0 is always the session's own identity
(`--provider`/`--model`, else `default_provider`/`default_model`); the new key lists what follows it:

```json
{
  "default_provider": "zai",
  "default_model": "glm-5.3",
  "failover_chain": ["anthropic/claude-sonnet-5-5", "zai/glm-5.3-flash"],
  "failover_retries": 3,
  "failover_base_delay_ms": 2000,
  "failover_max_delay_ms": 60000,
  "failover_cooldown_seconds": 300,
  "failover_quota_cooldown_minutes": 60,
  "failover_state_path": "/home/user/.cache/flowstate/provider-health.json"
}
```

The keys are flat on `cliConfig` (as `skills_paths`, ADR-013 D16), strictly decoded, and join the composition hash
when set. A repeated candidate is dropped (the router de-duplicates too). A profile does not carry a chain in v1 (D7).
The example path is the shape of the default, `os.UserCacheDir()/flowstate/provider-health.json` (Decisions, point 1);
a `failover_state_path` that is not absolute is `config_invalid` (a relative path would depend on the working
directory).
Unset keys take defaults: with only `failover_chain` set, the retry keys have Pi's numbers (retries 3, base 2000 ms,
cap 60000 ms, cooldown 300 s, quota cooldown 60 minutes); with only a `failover_*` tuning key and no chain there is one
candidate, so the tuning
keys give same-provider retry alone; with neither, nothing retries (D1).

### Explicit config only

`failover_chain` and every other `failover_*` key come from an explicit `--config` file, never from the ambient
`./flowstate.json`: the ambient file is rejected with `config_invalid` naming the key, the rule ADR-013 D16 gives
`skills_paths`. Reason: a chain decides which third party receives the user's prompts, files and tool results. A
cloned repository must not be able to add a provider to that set. There is no flag for the chain (D8). Ambient and
explicit configs are mutually exclusive (`loadConfig` reads one file), so a failover run needs `--config` on every
invocation, resume, `serve` and swarm included; the head can never come from an ambient file in such a run.

One honest note: the ambient file can already set `default_provider` and `default_model` today
(`config.go:decodeConfig` rejects only the skills keys). That is an existing exposure, bounded by the providers the
user has credentials for; it is not widened here, and whether to close it is an owner question.

### D-table

| # | Decision |
|---|---|
| D1 | The unit is an ordered chain of `(provider, model)` candidates built from the session identity followed by `failover_chain`; absent keys mean one candidate and today's behaviour, byte for byte. |
| D2 | `failover_*` keys are flat `cliConfig` keys, explicit `--config` only; the ambient `flowstate.json` setting any of them is `config_invalid`. They join the composition hash when non-empty. |
| D3 | Provider errors get one closed class set (`rate_limit`, `quota`, `overloaded`, `transport`, `auth`, and the non-failover `context_overflow`, `invalid_request`, `refusal`, `unclassified`), assigned by the adapters from evidence and never by string matching in the engine. |
| D4 | `rate_limit`, `overloaded` and `transport` are retried on the same candidate (bounded, jittered backoff, `Retry-After` honoured up to the cap), then fail over; `quota` and `auth` fail over at once. |
| D5 | Failover happens only before the first event of the attempt was consumed by the loop, because deltas are recorded as they arrive. After any event, a failure is the terminal `provider_error` as today, on the loop and on the text-only path alike. Dropping unexecuted tool calls would be safe (they run after the turn returns); the delta rule already forbids a mid-turn switch. |
| D6 | Candidate health is a cooldown file shared across runs (`failover_state_path`), written atomically under a lock, read as a hint: a bad, missing or hostile file fails open. It is read **per provider request** and a sticky candidate that has become cooling moves on at the next request. Only errors set cooldowns (no quota polling in v1). |
| D7 | Each failover appends `provider.failover {from, to, reason, code, attempt}`; the session identity and its hash do not change. Replay never calls a provider and never reads the cooldown file. Every start of a run or resume whose serving candidate differs from the last recorded one appends one (`from` is that last recorded candidate, else the session identity); reasons: the class, `cooling`, `resume` (section 5). A run with no `failover_*` key whose log holds no `provider.chain` writes none (resume cases: section 1). |
| D8 | The chain is config-only. `--provider` or `--model` given on the command line pins a one-candidate chain: no failover for that run. No `--failover` flag. `--model` alone also drops the chain. A pin skips D9 validation. |
| D9 | The Anthropic subscription route in a chain of a run with a tool surface (`hasToolSurface`) is refused at validation, not at failover time; so is it in **any swarm run**, whose coordinator always has the `delegate` tool. Each candidate authenticates with its own existing means; nothing is forwarded between providers. |
| D10 | Children use the root's chain, built over the child's model on the head candidate; a child never gets its own chain. The sticky candidate and the switch queue are per session, never process-global. Budget: the loop reserves once per provider request and retries do not reserve; the text-only path counts delta bytes (section 7). |
| D11 | When every candidate fails: terminal `provider_error` (exit 3) carrying the last error and an `attempts` list of `provider/model` names with class and count; no secret, no response body or header (the existing `error` field keeps the adapter message, as today). |
| D12 | A candidate whose resolved context window is smaller than the head's, or unknown while the head's is known, is refused at validation: the trigger works from the session identity's window. When `compaction.context_window` or a profile window is set, `ResolveContextWindow` returns it for every candidate and D12 is vacuous: nothing is compared and the user owns the claim; a child's replaced model is re-checked at child start, as a child `config_invalid`. |
| D13 | Tests use fake streamers and an injected clock; none may reach a real API or sleep in real time. |
| D14 | Out of v1: latency or health-ranked order, cost routing, quality routing, mid-turn failover, load balancing, quota polling, per-profile chains, a `--failover` flag. |

### 1. The unit of failover (D1, D2, D8)

The session's identity is candidate 0 so the existing flags keep their meaning and the recorded identity (D7) is the
thing the user asked for. `--provider`/`--model` is "the user said exactly this": it yields a one-candidate chain.
That makes the pin explicit: naming a concrete provider and model is the one way to say "no substitution".
Resume uses the same rule: the chain is
rebuilt from the explicit config at the head, never from the log.

The pin is not part of the session row, so a session created with `--provider zai` and resumed under a config with a
chain would silently become chained. To make that visible, each run computes `chain_sha256` (SHA-256 of the ordered
`provider/model` list; a pin is a list of one) and appends `provider.chain {sha256, pinned}` when it differs from the
last recorded value. It is written only when the config has a non-empty `failover_chain` (a pin under such a config
included) or the log already holds a `provider.chain`; a run with **no `failover_*` key** (or tuning keys and no chain)
writes neither `provider.chain` nor `provider.failover`, so its log is byte-identical to today's. A resume whose config
dropped the keys writes, **only when a `provider.chain` exists**, one `provider.chain {sha256: "", pinned: false}` (the
empty digest: the removal stays in the audit trail), and the start rule of section 5 then runs on the identity. Resume
proceeds under a changed digest and the event
records it: refusing would strand every session after a config edit, and the config is the user's explicit file. The
pin has two breadths: `--provider` and/or `--model` each drop the chain, so `--model` alone also yields one candidate.
D9 validation does not run for a one-candidate pin; today's behaviour holds.

### 2. What triggers failover (D3, D4)

Classification belongs in the adapters, which have the HTTP status and the provider's own code, exactly as
`ErrContextOverflow` is returned "only when it has evidence of the provider's overflow response" (`overflow.go`). A
new neutral typed error in `internal/provider` carries `Class`, the HTTP status, `Persist bool`
(set by the adapter: may the class be written to the cooldown file; false means this run only) and `RetryAfter`
(parsed from the
`Retry-After` header in seconds or HTTP-date, clamped), and wraps the adapter's own error so `errors.Is` still works.

| Class | Typical evidence | Same candidate first | Then | Cooldown |
|---|---|---|---|---|
| `rate_limit` | 429 without a quota marker (z.ai `1302`) | retry, up to `failover_retries`, delay from `Retry-After` else backoff | fail over | `Retry-After` else `failover_cooldown_seconds`; the candidate |
| `quota` | 402, or 429 whose code says quota or limit exhausted (z.ai `1113`) | none | fail over | `Retry-After`/reset else `failover_quota_cooldown_minutes` (60, the router's `QUOTA_COOLDOWN_MS`), persisted provider-wide when `Persist`; `1113` sets `Persist=false` (this run only) |
| `overloaded` | 529, 503, 502, 504, 500, in-stream `overloaded_error` | retry as above | fail over | the candidate, a fixed 30 s (a 5xx may be request-specific, so not `failover_cooldown_seconds` and never provider-wide) |
| `transport` | connect error, reset, net timeout, 408, in-stream `api_error`, a closed channel with zero events (run context not done; classified by the decorator, packet 3b), `zai.ErrStreamEnded` (`wrapErr` keeps it, `apikey.go:123`) | retry as above | fail over | none (not persisted) |
| `auth` | 401, 403, `zai.ErrUnauthorized`, `anthropic.ErrNotSignedIn` | none | fail over | this run only, never persisted |
| `context_overflow` | `ErrContextOverflow` | not a failover: compaction (ADR-010) | n/a | none |
| `invalid_request` | 400, 404, 413, 422, `ErrInvalidRequest`, `ErrInvalidModel` | none | terminal | none |
| `refusal` | a finish reason, not an error | none | not an error | none |
| `unclassified` | anything an adapter cannot evidence | none | terminal | none |

Per adapter route (read in `internal/provider/zai` and `anthropic`). A route does not always surface a status: the
in-stream error event has none.

| Route | Typed error | Evidence read | Decision |
|---|---|---|---|
| z.ai general and coding | `zai.APIError{Status, Code, Message}` | `Unwrap` maps 401 and 403 to `ErrUnauthorized`, overflow to `ErrContextOverflow`; `zai.go` | table above |
| Anthropic `api_key` | `anthropic.APIError{Status, Type, Message}`: `wrapErr` (`apikey.go:117-122`) **copies** the fields of a `zai.APIError` into a new value with `cause: errors.Unwrap(apiErr)`; the `zai.APIError` is not in the chain | 529 `overloaded_error` (`apikey_test.go:642`); `cause` keeps 401/403 as `ErrUnauthorized` | the classifier reads `anthropic.APIError` directly; same status table; `Type` is the code |
| In-stream SSE `error` event (`zai/anthropic.go:158`) | today `fmt.Errorf("zai: stream error %s: %s")`: no status, no typed error (`apikey_test.go:574,592` stream `overloaded_error`) | packet 1 gives it a typed error carrying `Type`; Anthropic's documented types (*recalled*): `overloaded_error` is `overloaded`, `rate_limit_error` is `rate_limit`, `authentication_error` and `permission_error` are `auth`, `api_error` is `transport` (an unspecified server fault: retried, never persisted), the rest `unclassified` | only eligible for failover as the first event (D5) |
| Anthropic subscription | `routeError`, `ErrNotSignedIn` | the binary's `api_error_status` is a raw field (`types.go:95`) and `parse.go:87-91` reduces it to `ErrNotSignedIn` for 401 and to a plain string otherwise | packet 1 types it (status on the error, `parse.go` in its paths); until then a head on this route fails over only on `ErrNotSignedIn` |

`wrapErr` (`apikey.go:123-131`) keeps only `Canceled`, `DeadlineExceeded`, `ErrStreamEnded` and `ToolProtocolError`, so
a
connect error, reset or net timeout loses its cause and could not be classified `transport`; packet 1 makes it keep the
net error. A `DeadlineExceeded` or `Canceled` that comes from the **run's own context** is terminal
(`session_cancelled`),
never `transport`: the classifier checks `ctx.Err()` first, including before a zero-event close becomes `transport`.

Status decisions: 500 `overloaded` and 408 `transport` (retry, then fail over; Pi's "5xx" retry covers 500); 403 `auth`
(the adapter already maps it to `ErrUnauthorized`); 404 `invalid_request` (an unknown model is configuration, and a hop
would hide it); 409 and any status without evidence `unclassified` (terminal). z.ai business codes seen in this repo:
`1302` is a 429 rate limit (`zai_test.go:214`); `1113` "Insufficient balance or no resource package" is a 429 the repo
met on a coding-plan key sent to the general endpoint (`registry_compat.go:10`, `coding_test.go:100`). `1113` is
ambiguous between a drained balance and a misconfigured `ZAI_PLAN`, so the zai adapter returns class `quota` with
`Persist=false` (fail over at once; the engine never matches the code) and nothing is written to the file: a
configuration error must not park `zai/*` for an hour. No other z.ai code is classified; `1308` appears nowhere in the
repo and is not used, so a 429 with any other exhausted-limit code is `rate_limit`: retried three times and cooled for
300 s although its window may last hours. Accepted in v1 (a wasted retry burst, then the next run's cooldown expires
and fails again); a code earns a `quota` row only when evidence in the repo names it.

Rules that follow from the table:

- An error with no class is **not** guessed into one: it is terminal. This is the same fail-closed stance as
  ADR-010 D10; an adapter that cannot tell does not get a failover by regex. (The router matches
  `/429|rate limit|quota|.../i` on the error message, which is fine for a personal extension and wrong for an engine.)
- Overflow wins over everything: a 400 or 413 body that says the context was exceeded is `ErrContextOverflow`, not
  `invalid_request`, and never a failover. Pi says the same in the other direction ("Do not rewrite rate limits or
  transient provider failures as context overflow", `docs/custom-provider.md`).
- A `Retry-After` larger than `failover_max_delay_ms` is not waited for: that candidate fails over now. This mirrors
  Pi's `retry.provider.maxRetryDelayMs` ("Maximum server-requested delay", `docs/settings.md`), without Pi's `0`
  disables-the-limit escape.
- Backoff is `min(max_delay, base_delay * 2^attempt)` with full jitter (a random delay in `[0, that]`). Pi documents
  the base, the cap and the attempt count (`docs/settings.md`) but no jitter; jitter is ours (reasoned, not
  documented in Pi) so that parallel children (ADR-009) do not retry in step.
- Defaults are Pi's: `failover_retries` 3, `failover_base_delay_ms` 2000, `failover_max_delay_ms` 60000, applied per
  key when others are set (see the config section). Pi's own
  guidance to keep provider-level retry at `0` is about handing quota errors to the agent layer, not a reason to
  skip them here: FlowState has no layer above the loop, so the loop is the agent layer.
- With no `failover_*` key set nothing retries (D1). A user who wants only same-provider retry sets
  `failover_retries` and no chain.
- A stream whose channel closes with zero events (and a run context that is not done) is a `transport` failure, not an
  empty answer. Today `zai.go:Stream` closes the channel silently on `io.EOF`, so the loop records an empty
  `assistant.message`. The **decorator** (packet 3b) classifies the close, not the adapter, so it affects only runs
  with a `failover_*` key and D1's "byte for byte unchanged" holds. The rule is safe only because the registry builds
  the z.ai adapter
  `WithFinishEvents` (`registry/registry.go:76`), so every successful stream carries at least a finish event; a route
  without finish events would turn a legitimate empty answer into a failover.
- **Truncated z.ai OpenAI-style streams.** `zai.go:246` and `coding_tool_stream.go:147` treat EOF without `[DONE]` as a
  clean end even after content, so a cut stream silently succeeds. Packet 1b (the one disclosed change to an existing
  success path) makes EOF without the terminator a
  `transport` failure on those routes: a **behaviour change** (a truncated stream was a success; it is now the terminal
  `provider_error` after an event, a failover candidate before one). It alters a live-verified success path, so it is
  its own packet (1b), after the classifier.

### 3. When it may happen (D5)

The loop records each text event as an `assistant.delta` the moment it arrives (`execloop.go:245`). A tool call is
only appended to the turn (`execloop.go:239-240`) and `executeCalls` runs after the turn returns, so tool calls do
**not** run mid-stream. So "the turn is not recorded yet" is true of the `assistant.message` only; deltas are already
events, and that alone is the reason for the rule. Therefore:

- A switch or retry happens only while **no stream event has been consumed** for the attempt: the first event on the
  channel is a typed error. That is "before the response body was consumed", which is also where Pi's
  `after_provider_response` hook sits (`docs/extensions.md`).
- After the first event of the attempt (text, tool-call or finish), an error is terminal exactly as today. v1 has no
  mid-turn failover: replaying the turn on another candidate would either duplicate recorded deltas in the log or
  require buffering the whole turn before recording, which removes streaming from every run to protect a rare case.
  Buffering is the alternative rejected below.
- Tool calls are not the reason. Dropping a failed turn's not-yet-executed calls and retrying elsewhere would be safe,
  since nothing ran; including "tool call" in the trigger is a conservatism, and the delta rule forbids the switch
  anyway. An executed tool is never re-run: calls run only after the turn ended, and the loop does not replay a
  turn. Pi's MCP rule is the analogy, not the justification ("Tool calls are not retried because the server may
  already have performed them", `docs/mcp.md`).
- Failover is scoped to one provider request. The next request in the loop starts from the **serving** candidate, not
  the head (the router's continuation rule: it returns `previous` unless that model is cooling, to keep the prompt
  cache and thinking signatures valid; `virtual-models.md` says the same). A run that failed over stays on the new
  candidate until that candidate fails **or becomes cooling**: the cooldown file is read before every provider request
  (D6), and a sticky candidate found cooling moves on, as the router's continuation rule does.

### 4. Health and cooldown state (D6)

The owner's router keeps a persisted file and the design is good, so it is adopted with one boundary. The cooldown file
(`failover_state_path`) is a JSON object `{"provider/model": <unix ms>, "provider/*": <unix ms>}`. Properties:

- **One read rule.** The file is read before **every provider request** (a stat and a read of a file capped at 64 KiB:
  cheap beside a model call), not only at run start. A sibling's 429 is therefore seen by a running child on its next
  request, which is what makes the file the swarm control (Decisions, point 2); a run that read it once would burn its
  own retries against a candidate a sibling already marked.
- **Written at the first error.** A run that sees a classified error writes **at the first such error** (a
  `rate_limit` is written before the
  retries, so parallel children do not each burn a retry burst; a run does not consult the file between its own
  retries). `transport` never cools, so a hard outage costs each new run one retry burst: accepted in v1.
- **Write mechanics:** take an advisory lock on a sibling `<path>.lock` file (bounded wait,
  then skip the write: a missed cooldown is the accepted failure), read, merge by `max` of expiries, write an
  `O_EXCL` temp file in the same directory (mode 0600), rename. The router's `Math.max` is only an in-process merge;
  the lock is what makes the packet-3c oracle true across processes. Expired entries are dropped on read.
- **Platform split** (the CI matrix includes `windows-latest`, `ci.yml:212`; `make preflight` also runs
  `GOOS=windows go vet`, `Makefile:145`). The repository already solved the lock:
  `internal/store/leaselock_unix.go` takes an exclusive `flock`, `leaselock_windows.go` an exclusive `LockFileEx` range
  on the first byte, and notes that Go opens files sharing READ|WRITE only, so an open lock file cannot be deleted. Its
  helpers are unexported, so packet 3c copies the pattern into `health_unix.go` (tagged `//go:build !windows`) and
  `health_windows.go` of a new adapter
  package, `internal/providerhealth`. A new internal area needs an owner registered in a **prior** PR: the checkers run
  from the base commit (`scripts/base_checkers.py`), so a PR cannot register the package it adds. Packet 0 therefore
  registers it as PR #496 did `internal/skill` (`layout.go` `knownOwner`, `imports.go` `isAdapter`, `layout_test.go`,
  the `rules/ARCHITECTURE.md` and `docs/architecture/OVERVIEW.md` rows). This is smaller than burying a file adapter
  in `internal/store`, which owns session
  persistence and would blur its boundary. `internal/app` constructs the store (in `failover.go`) and sees only a
  small interface with three methods (`Read` before every request, `Mark` at the first error, `Clear` on success);
  `cmd/flowstate` may import only `internal/app` and `internal/server` (`imports.go:45`), so it
  passes the path and config to an app constructor; a shared helper would be a refactor prerequisite). The owner check
  needs `syscall.Stat_t` and exists only in
  the Unix file; on Windows it is **skipped** (documented: no `Stat_t`; the user cache directory's ACL is the control),
  while the symlink or reparse-point, regular-file, size and expiry checks run on both. Renaming over a file another
  process has open can fail on Windows: retry the rename once, then skip the write (a missed cooldown is a hint loss).
- Hardening on read, because a file in a user cache is still input: refuse a symlink, a non-regular file or (Unix) one
  not owned by the user; cap its size (64 KiB); clamp every expiry to `now + max cooldown` so a far-future entry cannot
  park a head indefinitely; any refusal is "nothing is cooling". The directory is created 0700; an **existing**
  directory that is not owned by the user or is group or world writable (Unix) makes the whole file untrusted, read and
  write, with one stderr line naming the reason (a default `umask 002` can cause it; silence would hide it). Whenever
  the
  file is untrusted, or `os.UserCacheDir()` fails, the run uses the in-memory store: that is its live fallback.
- A success clears the candidate's entry and its `provider/*` entry (the router does the same: a live success outranks
  a parsed error).
- It is a **hint, not a gate**. Unreadable, corrupt, or missing means "nothing is cooling". If every candidate is
  cooling, the one with the earliest expiry is tried anyway (section 5 says what the log gets); the router refuses
  ("all candidate models are
  rate-limited; earliest reset ...") but a refusal built on a guessed default duration can lock a user out of a
  provider that has recovered. This is a deliberate difference.
- It never affects replay or the session log's meaning. Which candidate served is recorded as events (D7), so the file
  is an input to a *decision* that is then logged, never an input to reading the log.
- Content: names and expiry times only. No error text, no headers, no credentials.
- Only errors set cooldowns in v1. The router also reads `router-quota.json` (written by a separate monitor,
  `quota-monitor.ts`) and demotes at `softPct` 80 (Opus 60) and skips at `hardPct` 97. The CLI does not read a
  quota-like file in v1: no provider adapter in this repository fetches usage, the thresholds depend on a monitor
  FlowState does not own, and the router itself only trusts it for ten minutes. The seam is left open: the candidate
  selector takes a `Pressure` function returning a percentage per provider, which v1 wires to nothing.
- Auth failures are never persisted: a user who signs in again should not wait out a stale cooldown.

### 5. Identity, events and accounting (D7)

The session's recorded `provider`/`model` and `config_sha256` do not change on failover: a session is created for an
identity, and the hash pins composition (ADR-005), including the chain. Failover changes the **serving candidate**.
That state is **per session**: the decorator is shared by the root, every child, the swarm coordinator and the
summariser, so it keeps nothing process-global. The loop creates one session state (sticky candidate, switch queue)
and carries it in the request context; child A's switch cannot reach child B's log or serving candidate:

```json
{"type":"provider.failover","actor":"engine","payload":{
  "from":"zai/glm-5.3","to":"anthropic/claude-sonnet-5-5","reason":"rate_limit","code":"429","attempt":4}}
```

- `from` and `to` are `provider/model`; `reason` is the class; `code` is the HTTP status or adapter code as text;
  `attempt` is the number of requests already made against `from` in this turn. No message, no header, no body.
- The event is appended by the loop (the decorator holds no writer). The switch travels by a **side channel**, not a
  new `StreamEvent` kind: the decorator records it on the session state in the request context before it forwards the
  first event, and the loop drains it before consuming that event or error, so ordering is deterministic. A new kind
  would touch `internal/provider/types.go` and `StreamValidator`, the vocabulary every adapter conforms to, for a
  concern the adapters must not know; the context value keeps both out of the packet's paths.
- The decorator rewrites `ChatRequest.Model` to the candidate's model and clamps `MaxTokens` to the candidate's table
  cap when it has one (`ResolveMaxOutput` is derived from the session identity, `execloop.go:232`; an explicit
  `--max-tokens` passes through, clamped only downward).
- **Compaction summarises on the serving candidate.** `compacttrigger.go:112` sends the summary with `cfg.Streamer` and
  `cfg.Session.ModelID` (the head), and `compactRun.fail` (`:135-145`) only stops the trigger for the run, so once the
  head
  is out of quota every compaction fails and the run meets a context overflow on the fallback. Decision: the summariser
  uses the session's **current serving candidate**: it is given that candidate's *undecorated* streamer and model (the
  decorated streamer is not used by it, so a summary never retries or fails over on its own) through a new
  `ExecLoopConfig` field in `execloop_types.go`, plumbed into `compactOnce` in `compacttrigger.go`. `context.compacted`
  records the model that actually summarised. **Exception to ADR-010 D5** ("the session's own provider and model write
  the summary"): after a failover the serving candidate writes it; ADR-010 D5 gets a one-line pointer here, as ADR-012
  amended in place (`ADR-012-lifecycle-hooks.md:661`). A summariser failure
  stays non-terminal, and with no retries one transient error disables compaction for the rest of the run: accepted.
  Packet 5b owns both files. `session compact` resolves `sess.Provider` itself: it stays undecorated (a manual summary
  never fails over) and, in 5b, takes the serving candidate from the last recorded `provider.failover` `to`, so a
  failed-over session is not summarised by the exhausted head; until 5b it is unchanged.
- **Start of run or resume.** The run reads the cooldown file and chooses its **starting candidate**: the first
  non-cooling candidate, or, when all are cooling, the one with the earliest expiry. Let `last` be the `to` of the last
  `provider.failover`, else the session identity. When the starting candidate differs from `last`, the run appends one
  `provider.failover {from: last, to: <starting>, code: "", attempt: 0}` before the first request: `reason: "cooling"`
  when the choice skipped a cooling candidate (the all-cooling case included), `resume` otherwise (a resumed run
  returning to the head after a failover). A start equal to `last` writes nothing. So "served by" is always derivable,
  and the first start of a run has `from` = the identity. A sticky candidate found cooling mid-run appends `cooling`
  with `from` the sticky candidate.
- **Text-only runs.** `runTurnOrLoop` hands a run without a tool surface to `app.TurnWithOptions`, which streams
  directly (`turn.go:97`). The decorator wraps the streamer at the resolution point in `sessionrun.go` (serve and
  swarm: packet 5a), before
  `runTurnOrLoop`, so both paths receive it. `Turn` creates the session state and carries it in the context as the loop
  does; it drains the switch queue once, before it consumes the first event or error of its single request (one request
  per turn), appending `provider.failover` through its own writer; all candidates failing goes through its
  `recordProviderFailure` with the `attempts` list. This is the only path where the subscription route may sit in a
  chain (D9 refuses it for runs with a tool surface and for swarms).
- Per-candidate accounting is derived: each `assistant.message` already carries the turn's usage
  (`assistantMessagePayload`, `execloop.go:251`); joining it to the serving candidate gives usage per candidate. Budget
  counting in the loop is one fixed reservation per provider request (`reserveExecBudget`, `execloop.go:196-201`);
  retries inside the decorator are invisible to it and **do not reserve**. The text-only path has no reservations: it
  counts delta bytes (`turn.go:215`), and a failed attempt streams none, so retries cost nothing there either.
- `session show`/`doctor` print the identity as today plus, when a failover happened, `served by: <list>` derived from
  the events. `session doctor` ignores the cooldown file.
- Resume starts again at the chain head (the start rule above appends `resume` or `cooling` when that differs from the
  last recorded serving candidate): the cooldown file tells the new run whether the head is still cooling,
  which is fresher than anything in the old log. The log is history; the file and the clock are the present. A resumed
  run does
  not inherit "sticky" from the dead run (a router `continuation` is within a live run only). Resume matters only
  after a crash or a budget pause: a session that failed on a provider error is `failed`, and `loadRunnableSession`
  (`sessionrun.go:294`) accepts only `active` and `paused`, so a failed run cannot re-hit a cooling provider.
- Replay (ADR-002, ADR-006) reads events and never asks a provider. The earlier claim that `provider.failover` is
  ignored by every projection was wrong: `LoadSessionHistory` fails closed on unknown types. The **readers** and what
  each must do with `provider.failover` and `provider.chain`:
  - `internal/app/history.go` (`historyState.accept`): fail-closed allow-list (`default: ErrInvalidHistory`). Both
    types join the metadata case that never clears pending calls or a stream. Packet 2 makes this change, before any
    writer exists.
  - `execreplay.go` (`historyRebuild.accept`): no default case; ignores them. Unchanged, covered by a spec.
  - `session_recovery.go` (`crashedFromEvents`): looks for run activity and the last `turn.start`/`turn.end`; ignores
    them. A failover alone is not run activity.
  - `delegateresume.go` (`countTurns`): counts messages, deltas and calls; ignores them, so a failover costs no turn.
  - `sessiondoctor.go`: ignores them; `session show` prints them (packet 4).

### 6. The Anthropic subscription policy (D9)

ADR-008 is a policy line: the OAuth route runs only the user's own `claude` binary, unmodified, and refuses tools.
Failover must not route around it:

- **Config validation, not failover time.** When the run has a tool surface (`hasToolSurface`, `sessionrun.go:471`:
  allowlist flags or config allowlist,
  `--workdir`, `--agents`, `--max-turns`) **or is any swarm run** (`hasToolSurface` is not consulted on that path
  and the coordinator always has `delegate`, `internal/app/swarmexecute.go:176`; the binary would refuse it,
  `ErrUnsupportedTools`),
  a chain whose candidate resolves to the subscription route
  (`anthropic` with `FLOWSTATE_ANTHROPIC_AUTH` unset or `oauth`, `registry.go:resolveAnthropic`) is `config_invalid`
  naming the candidate, before any request. Resolving does not run the binary, so validation is cheap and safe. The
  route stays usable as the head or as a fallback of a **text-only** run. Detection is a type assertion on what the
  resolver returns for the candidate (the subscription adapter type, as opposed to the API-key one). The resolver is
  the one the CLI already injects, `providerResolver` (`cmd/flowstate/sessionrun.go:19`, which specs swap): the app
  constructor takes it as a parameter and the cmd layer passes it, so ONE function resolves the head, every fallback
  and the D9 detection, and no spec reads the environment (D13). **`serve` evaluates D9 per request**, after
  `applyRunDefaults`, because the request body decides whether a run has a tool surface (`max_turns > 0` counts,
  `serverun.go:53`): a request that would run tools with a subscription-route candidate is refused `config_invalid`
  for that request. The route
  comes from the environment, so a chain
  cannot hold both Anthropic routes; under the default (`oauth`) the `anthropic/claude-sonnet-5-5` example above is
  refused for every tool run and needs `FLOWSTATE_ANTHROPIC_AUTH=api_key`.
- **Failover into it mid-run is therefore impossible for a tool run or a swarm.** Failover *out of* it (auth class:
  `ErrNotSignedIn`) is allowed: nothing is forwarded, the next candidate authenticates itself.
- The decorator resolves each candidate through that same injected resolver. It never sets `FLOWSTATE_ANTHROPIC_AUTH`,
  `FLOWSTATE_CLAUDE_BIN`, or any credential variable; it never copies a key, token or header from one adapter to
  another; a candidate with no credentials is refused at validation like a one-provider run is today.
- The `claude` binary is launched exactly as ADR-008 specifies and nothing wraps it: retry and failover live above the
  `Streamer`, so the binary sees one ordinary request per attempt.
- `api_key` mode of the same provider is a different route and a different candidate; it is allowed with tools
  (ADR-008, `WithAnthropicTools`). The route is chosen by the environment at resolve time, as today, never inferred.

### 7. Swarms and delegation (D10)

The streamer is shared by the root and every child (`execloop_session.go:131-137`, `delegate.go:339`,
`internal/app/swarmexecute.go:265,283`), so the decorator is shared with it. Children use the **root's chain**, not a
chain of
their own:

- A child's profile `model` (not `inherit`) replaces the model of candidate 0 for that child; candidates after it keep
  their own models. A profile with no `inherit` keeps working as today when there is no chain.
- A profile cannot set a provider or chain (no such field exists, `agent_types.go:86-87`) and v1 adds none: a profile is
  a markdown file that may come from a project, and the chain is explicit-config-only (D2).
- Cooldowns are shared through the file, read per request (D6), so a rate limit hit by one parallel child (ADR-009
  parallel delegation) is seen by its siblings on their next request. The serving candidate is not shared: each child
  has its own session state
  (section 5), and a child's profile model changes only that child's candidate 0.
- One budget pool: the loop reserves one fixed `TurnBudget` per provider request (`reserveExecBudget`); the decorator's
  retries and hops happen inside that request and do not reserve again (the text-only path counts delta bytes). Child
  results and `final-message` semantics
  (ADR-009) are
  unaffected, and a child failing with all candidates exhausted surfaces as the ordinary child provider failure
  (`delegate.go:429` already treats `ErrProvider` as a failed child).

### 8. Surfaces (D8, D11)

- **CLI:** config only. `--provider`/`--model` pin a one-candidate chain. A `--failover` flag is not added: the chain
  cannot come from a flag the ambient or a script could vary silently, and a flag would be a second way to say it
  (the reason ADR-013 D16 gives for `--skills-path` is the opposite: there the flag is the explicit act; here the
  explicit act is the config file).
- **Events:** `provider.failover` (D7). The final failure keeps today's `provider.error` event with `terminal: true`
  and gains an `attempts` array: `[{"candidate":"zai/glm-5.3","class":"rate_limit","attempts":4}, ...]`.
- **Errors:** all candidates failed is `provider_error`, exit 3, HTTP status as today; the message names the last
  error and lists candidates and classes. It carries no response body and no header.
- **HTTP run endpoint (`serverun.go`):** same chain from the server's explicit config; a request body may not carry a
  chain (the body already carries `provider` and `model`; those are the pin).
- **JSON schema:** no change. `schemas/cli.json` (`session-events`) takes `type` as any string and `payload` as any
  object, so the new types are valid already; the event documentation is in the guide (packet 6).

### 9. Tests (D13)

Every spec uses a fake `provider.Streamer` scripted per candidate, an injected clock and an injected randomness source.
No spec resolves a real provider or reads the environment for keys, and backoff never sleeps in real time. The
Ginkgo v2 rules apply: one expectation per spec, isolated fixtures, race and randomised order.

### 10. Not in v1 (D14)

Health-ranked order by latency, cost routing, model-quality routing, mid-turn failover, load balancing across
candidates, quota polling, per-profile chains and a `--failover` flag. Each is a later ADR with its own evidence.

## What Pi's router does that this ADR adopts and what it does not

What `model-router.ts` and `router.json` do (read in full):

- A **lane** is a named chain: a `head` list plus an optional shared `tail` (`"tail": "fallback"` points at
  `tails.fallback`), de-duplicated. Eight lanes exist (`deep`, `smart`, `code`, `bulk`, `fast`, `free`, `local`,
  `vision`). The router registers each as a Pi virtual model, so the lane name *is* the model the user selects.
- On a `retry` it starts at the candidate after the failed one and walks the chain, wrapping around. On a
  `continuation` or `direct` request it keeps the previous model unless that model is cooling.
- **Reactive health:** on a failed assistant message it matches the error text for `429|rate limit|quota|limit
  exhausted|too many requests`, extracts a reset time from the message (`reset at <date>`, `X-RateLimit-Reset`), else
  applies 5 minutes (`RATE_LIMIT_COOLDOWN_MS`) or 60 minutes for quota-style messages (`QUOTA_COOLDOWN_MS`), and writes
  `router-health.json` as `{"zai/glm-5.4": <ms>, "zai/*": <ms>}`: per-model keys plus provider-wide keys for z.ai, for
  Copilot "quota exceeded" and for the OpenRouter free tier. A successful message clears the model and its provider-wide
  key.
- **Proactive pressure:** `router-quota.json` (from `quota-monitor.ts`) holds usage windows per provider; at `softPct`
  80 (`softPctByModelSubstring: {"opus": 60}`) a provider in `strainedProviders` (`anthropic`) is demoted behind the
  last `preferInstead` (`zai`) candidate; at `hardPct` 97 it is skipped. Quota data older than ten minutes is ignored
  ("stale: fail open").
- When everything is cooling it throws "all candidate models are rate-limited; earliest reset <time>".

| Router behaviour | This ADR | Why |
|---|---|---|
| Ordered chain per named lane, shared tail | **Adopted**: one ordered chain, `failover_chain`; no lanes and no shared tails in v1 | A lane is Pi's virtual-model selection; FlowState has a `--provider`/`--model` pair. Named lanes are a later layer over the same chain |
| Candidate written `provider/model` | **Adopted** | Same shape, one parser |
| Stay on the serving model for continuations | **Adopted** (D5) | Prompt cache and thinking signatures, as `virtual-models.md` says |
| Cooldown file, atomic write, per-model and provider-wide keys, success clears | **Adopted** (D6), with the provider-wide key set by class (`quota`) rather than by a hard-coded provider name | A hard-coded `zai/*` is a personal setting; class is evidence |
| Reset time from the message, else 5 min / 60 min | **Adopted in intent**: `Retry-After` or the provider's reset, else `failover_cooldown_seconds` (default 300) | The router parses message text because it only sees a string; adapters here see the header |
| Classification by regex on the error string | **Not adopted** | The engine must not guess (D3); adapters classify from status and code |
| Skip all cooling candidates, error when none left | **Not adopted**: try the earliest-expiring one | The file is a hint; a guessed duration must not lock a user out |
| Proactive quota pressure (`softPct`, `hardPct`, `preferInstead`, `strainedProviders`) | **Not in v1**, seam only | No adapter here fetches usage; depends on an external monitor; errors alone are enough to start |
| Retry on the same model with backoff | Not in the router (Pi's own `retry.*` does it) | **Adopted** from Pi's `retry.*` numbers (D4) |
| Walks the chain on a failed turn, incl. after partial text (inferred: the router only reacts to `retry` requests) | **Not adopted**: pre-first-event only (D5) | FlowState records deltas as events |
| Router state lives outside the session | **Adopted with a boundary**: the decision is logged, replay never reads the file (D7) | Replay must be deterministic |
| Loaded from `~/.pi/agent/router.json` (user scope only) | **Adopted**: explicit config only (D2) | The user's file, never a repository's |

## Consequences

- A run can survive a rate limit, overload or lost quota on one provider without the user re-running it, and the log
  states every switch (`provider.failover`; retries leave no event), so reviews and `session show` can explain a
  changed answer.
- Behaviour with no `failover_*` keys is unchanged (except the resume cases in section 1), including the logs, the hash
  and the exit codes. Nothing is enabled by default and no key is ambient, so a repository cannot widen the set of
  providers that see a prompt.
- Adapter work: the two adapters get one shared typed error and classification evidence; copilot is not in the
  registry (`registry.go:Resolve` knows `zai` and `anthropic`), so it needs a resolver entry before it can be a
  candidate; that is outside this ADR.
- Retry plus failover can lengthen the wall time of a failing run by the backoff sum (with the defaults up to about 14
  seconds of backoff per candidate under full jitter, mean about 7, more when `Retry-After` asks for up to 60
  seconds); the budget pool counts tokens, not time.
- **Cost of D5, stated plainly.** A failure after the first delta (one 529 mid-stream is the common case) is terminal:
  `failExecTurn` marks the session `failed`, `loadRunnableSession` resumes only `active` or `paused`, and the
  orphaned deltas stay in the log. A long tool session can end irrecoverably. v1 accepts this as a first slice; the
  follow-up ADR is a discard marker (an event that voids the unfinished turn's deltas) plus leaving the session
  non-terminal so it can be resumed or retried. Pre-first-event failover covers only failures at the start of a request.
- `provider.failover` and `provider.chain` are new event types: they need the `history.go` accept-list change (packet 2)
  and a negative oracle, or every logged failover makes `LoadSessionHistory` fail.
- A candidate with a smaller or unknown window is refused (D12) so compaction keeps working from the head's window; a
  router lane such as `zai/glm-5.4` (not in `windowTable`) needs `compaction.context_window` set explicitly.
- `deadcode ./...` runs in CI on every PR (`ci.yml:197-203`; `Makefile:114`), so the packet plan is sliced so that every
  packet ends reachable from `main`; see the plan.
- Truncated z.ai OpenAI-style streams (EOF without `[DONE]`) stop being silent successes (packet 1b): the one change to
  an existing success path, so a run that was cut mid-answer now fails as `provider_error` after an event.
- A head on the Anthropic subscription route fails over only on `ErrNotSignedIn` until packet 1 types
  `api_error_status` (`parse.go`), which it does.
- A switch loses the provider's prompt cache for the next request (Pi's docs say so); the cost is accepted and visible
  as usage in the events.
- A run on a fallback may have a different model quality and a different tool-call format. The loop's tool contract
  (`tool_contract.go`) is provider-neutral and every candidate is held to it; a candidate that cannot honour a request
  fails it as `invalid_request`, which is terminal rather than a silent hop.
- The persisted cooldown file is one more piece of state outside the store: a single user-owned file, never trusted,
  never read by replay. On Windows its owner is not checked (section 4).

## Alternatives rejected

- **A. Per-profile chains.** A profile is a markdown file that may live in a repository; a chain on it would let a
  project route prompts. If profiles ever pick a provider it is a separate decision.
- **B. Buffer the turn so mid-turn failover is possible.** Removes streaming for every run to cover a rare case.
  Tool calls are not the obstacle (they run after the turn returns); the cost is the lost streaming and the delayed
  `assistant.delta` events.
- **C. Fail over on any error.** Turns an invalid request or an overflow into a hop across providers, repeating a
  failing prompt and hiding bugs; Pi keeps overflow separate for the same reason.
- **D. In-process cooldown only.** Loses what parallel runs learn; the router's shared file proves itself daily.
- **E. Read quota state in v1.** Needs a usage source FlowState does not own; errors are enough, and the seam is left.
- **F. A `--failover` flag or an environment variable for the chain.** A second way to say a trust-changing thing, and
  an environment can be set by a wrapper script the user never reads.
- **G. Ambient `flowstate.json` chain.** A repository would choose where prompts go. Refused like ADR-013 D16.
- **H. Record a `provider.served` event on every turn.** Doubles the event count and changes every log; derivation from
  `provider.failover` is enough.
- **I. Failover inside each adapter.** Each adapter would need the other providers' credentials. The decorator above the
  `Streamer` keeps each adapter ignorant of the others.
- **J. Route around the subscription refusal by dropping tools on failover.** Changes what the run is allowed to do
  silently; the refusal is at validation, loud, before the run.

## Packet plan

Code packets are sized against the `feat` budget (1200 lines, 15 paths; `.env.ci`, read by
`scripts/pr_review_budget.py`),
the docs packet against the docs budget (2000 lines, 10 paths). `deadcode ./...` runs in CI on every PR, so **every
packet must end reachable from `main`**; a packet may not wait for a later one to be called. Sizes are estimates; the
exact path list is in each PR, and a packet that nears 1200 lines or 15 paths is split before it is exceeded. This ADR
is
one docs PR of its own.

| # | Packet | Size | Negative oracle (a spec fails if…) |
|---|---|---|---|
| 0 | Register the owner: `internal/providerhealth` in `scripts/code-contract/layout.go` (`knownOwner`), `imports.go` (`isAdapter`), `layout_test.go`, and the `rules/ARCHITECTURE.md` and `docs/architecture/OVERVIEW.md` rows (adapter: no application, runtime or CLI dependency; standard library and `golang.org/x/sys`), as #496 did (`git show 49f2a529 --stat`: 5 paths) | about 40 lines, 5 paths | the `layout_test.go` entries fail unless `internal/providerhealth/types.go` is a known owner, and unless `providerhealth` importing `internal/app` or `cmd/flowstate` is refused |
| 1 | Typed errors and classes in the adapters, reachable through today's error path (the adapters return the typed error, the loop's existing `ErrProvider` mapping carries it): `internal/provider/failure.go`, `failure_types.go`; `zai/zai.go`, `zai/coding.go`, `zai/anthropic.go` (the `APIError` sites, the in-stream `error` event typed with `Type`, `ErrStreamEnded` as `transport`); `anthropic/apikey.go` (`wrapErr` keeps the net error), `anthropic/parse.go` (types `api_error_status`); tests. `Retry-After` seconds and HTTP-date parsed and clamped; the typed error carries `Persist bool`, set by the adapter (`1113` false) | about 700 lines, 13 paths | a 429 is `invalid_request`; a 400 that says the context was exceeded is anything but `ErrContextOverflow`; an error without evidence gets a class; `errors.Is` of the adapter's own error stops working; `Retry-After` is lost, negative or unbounded; an API key appears in the error text; a connect or reset error on the `api_key` route has no cause; an in-stream `overloaded_error` is `unclassified`; the subscription route's 429 or 529 is a plain string; 1113 has `Persist=true` or 1302 is not `rate_limit`; 500, 408, 403 or 404 gets another class than the table's; 409 gets a class |
| 1b | Truncated z.ai streams: `zai/zai.go:246`, `zai/coding_tool_stream.go:147`, tests: EOF without `[DONE]` is `transport` | about 150 lines, 4 paths | EOF without `[DONE]` after content is a clean end; a stream that ends with `[DONE]` stops succeeding |
| 2 | History readers first: `internal/app/history.go` accepts `provider.failover` and `provider.chain` as metadata, plus its spec | about 80 lines, 2 paths | a log containing either type is rejected by `replaySessionHistory`; an unknown type is no longer `ErrInvalidHistory`; either type clears pending calls or a stream; `execreplay`, `countTurns` or `crashedFromEvents` counts them as a turn or as activity |
| 3a | Config and validation, no decorator yet: `cmd/flowstate/config.go`, `types.go`; `internal/app/failoverconfig.go`, `failoverconfig_types.go`; strict decode, defaults, composition hash (through a variadic helper like `effectiveSkills`, so the three `compositionSHA256` call sites in `sessioncmds.go`, `serverun.go` and `swarmexecute.go` change only in 3a and 5a), D8 pin rules, D9 and D12 validation, absolute `failover_state_path`; **until wired, every surface that is not wired refuses** (`config_invalid` naming it, by a surface argument to the config check in `config.go`: any `failover_*` key in 3a; after 3b a non-empty `failover_chain` everywhere, `failover_state_path` everywhere until 3c (3b has no file store, so it refuses the key rather than ignore it; 3c accepts and uses it), and any `failover_*` key on `serve` and swarm); tests | about 450 lines, 6 paths | an ambient `flowstate.json` with any `failover_*` key loads; a relative state path loads; `--provider` still runs a chain; a tool run with the subscription route in the chain validates; a swarm run with it validates; a smaller or unknown window is accepted, or a configured window is compared; a one-candidate pin runs D9; `--model` alone keeps the chain; a duplicate candidate is kept; a missing key changes today's hash, log or exit code; a refused surface ignores a key silently |
| 3b | The decorator, wired at the one resolution point in `sessionrun.go` for **both** run paths (loop and text-only), retry only: `internal/app/failover.go`, `failover_types.go`; `cmd/flowstate/config.go` (opens the tuning keys on `run`, but not `failover_state_path`); backoff and jitter, per-session state, an **in-memory** cooldown store behind the three-method interface (`Read`, `Mark`, `Clear`); the `ClassOf` accessor over the typed error (used by the decorator, so it is not dead); the switch queue's push side (its drain accessor is packet 4's); the head candidate takes the request's model; tests | about 900 lines, 7 paths | the decorator sends the head's model or `MaxTokens` to another candidate, or overrides a child's profile model; `Retry-After` over the cap is slept; delay exceeds the cap or has no jitter; cancel during backoff does not end `session_cancelled` at once; an unclassified, `context_overflow` or `invalid_request` error retries; a rate-limit cooldown is written only after the retries; a closed channel with zero events is not `transport`, or is `transport` when the run context is done, or changes the outcome of a run with no `failover_*` key; any spec uses a real API, `time.Sleep` or the real clock |
| 3c | The cooldown file, in a new adapter package: `internal/providerhealth/health.go`, `health_types.go`, `health_unix.go` (flock, owner check), `health_windows.go` (`LockFileEx`, owner check skipped, rename retried once then the write skipped), a Unix-tagged owner spec, `suite_test.go` and the store specs, `config.go` (accepts `failover_state_path`), the `README.md` package-table row for `internal/providerhealth`, `internal/app/failover.go` constructs it (`sessionrun.go` only calls the app constructor with the path; the in-memory store stays the live fallback when `os.UserCacheDir()` fails or the file is untrusted); per-request read | about 450 lines, about 11 paths with tests | a corrupt or unreadable file blocks a run; `os.UserCacheDir()` failing fails the run; all-cooling refuses instead of trying the earliest; the file holds an error message, a header or a key; a success leaves a cooldown; two concurrent writers lose the later expiry; a symlink, oversize, foreign-owned (Unix) or far-future file, or an existing group-writable directory, parks a candidate or is untrusted without the stderr line; the temp file is not `O_EXCL` in the same directory; an `auth` failure is persisted; a `quota` error with `Persist=false` (`1113`) writes to the file or parks `zai/*`; `cmd/flowstate` imports `internal/providerhealth`; a 5xx cooldown is provider-wide or longer than 30 s; the file is read only at run start; a sticky candidate that became cooling stays; the Windows build does not compile (`GOOS=windows go vet`) or its failed rename aborts the run; replay or `session show` reads the file |
| 4 | Events and projections; the chain gate stays: `execloop.go`, `execloop_types.go`, `turn.go` (the text-only drain) append `provider.failover` (class, `cooling`, `resume`), `provider.chain` and the `attempts` on the terminal `provider.error` (`attempts` is exercised live by retry-only runs; `provider.failover` and `provider.chain` stay unreachable **live** until the gate lift in 5b, and are exercised by fake streamers in specs). `deadcode ./...` does not count test files (`ci.yml:203` and `Makefile:114` run it without `-test`), so reachability is static from `main`: packet 4 defines the switch-queue drain accessor and calls it from `execloop.go` and `turn.go`, and calls the event writers from there, so nothing depends on a test caller; `session show`/`doctor` "served by", per-candidate usage; tests | about 700 lines, 12 paths | a failover writes no event; a start whose candidate differs from the last recorded one (head cooling, all-cooling earliest expiry, or a resume after a fallback served) writes none, or one whose `from` is not the last recorded candidate (the identity for a first start); a start equal to the last recorded candidate writes one; a run with no `failover_*` key writes `provider.chain` or `provider.failover`, or its log differs from today's by a byte; a resume whose config dropped the keys writes anything when no `provider.chain` exists, or fails to write the empty-digest `provider.chain` and, only when the last recorded candidate differs from the identity, the `resume` event; `provider.chain` is not appended when the digest changed on resume; child A's failover is written to child B's log; a switch happens after one delta, tool call or finish event, on the loop or on the text-only path; a tool call is delivered twice; a text-only run whose subscription-route head fails with not-signed-in does not fail over (the subscription route may sit in a chain only for tool-free runs, D9); the text-only path drains the queue more than once or after the first event; all failing is not `provider_error` with the attempts; `show` prints a candidate for a run that did not fail over; usage per candidate does not sum to the session's |
| 5a | Swarm, serve and children on the chain: `internal/app/swarmexecute.go`, `cmd/flowstate/swarmexecute.go`, `cmd/flowstate/serverun.go` (D9 per request, the composition-hash call), `execloop_session.go`, `delegate.go` if the child model replacement needs it; tests. The gate stays | about 500 lines, about 8 paths with tests | a child sets its own chain; a profile model changes the fallbacks' models; a child's replaced model with a smaller window than a fallback starts; the server accepts a chain in the body; credentials of one candidate reach another; a retry reserves budget again; a sibling's 429 is not seen by a child on its next request; a swarm chain containing the subscription route is not `config_invalid`; a serve request with `max_turns > 0` and a subscription-route candidate runs |
| 5b | Compaction on the serving candidate, `session compact`, **and the gate lift**: `compacttrigger.go`, `execloop_types.go` (the new `ExecLoopConfig` field, set by the decorator's constructor in `failover.go` for the root, and copied by `execloop_session.go`, `delegate.go` and `coordinatorLoopConfig` where they build a child's or the coordinator's loop), `cmd/flowstate/sessioncompact.go`, `config.go` (the gate); tests | about 400 lines, about 7 paths with tests | a non-empty chain loads while any surface is unwired, or the gate stays after all are wired; compaction after a failover summarises on the serving candidate and records that model in `context.compacted`; the summary goes through the decorated streamer; `session compact` of a failed-over session uses the head; a resumed run starts at anything but the head; the subscription binary is launched with changed arguments or environment |
| 6 | Docs only: a failover guide with a config example and the event documentation, the README link to the guide | docs, 3 paths | the doc example is not accepted by `config` validation; `make check-documentation` link check fails |

Order is 0, 1, 1b, 2, 3a, 3b, 3c, 4, 5a, 5b, 6. The chain is switched on only in the **last code packet** (5b), when
compaction on the serving candidate, children, swarm and `serve` are wired; before it each unwired surface refuses a
chain explicitly (3a) rather than ignoring it, so no intermediate head runs a half-wired chain and every packet stays
usable. Reachability: 1 and 1b are called by the adapters on today's path; 2 extends a reader the loader already calls;
3a is called from `loadConfig`; 3b from `sessionrun.go` (retry-only, in-memory cooldown); 3c is selected by
`internal/app` (`failover.go`) from that wiring; 4, 5a and 5b extend callers that exist. Dependencies: 0 precedes 3c (an
owner must be on the base); 1b needs 1; 3a needs 2; 3b needs 1 and 3a; 3c needs 3b; 4 needs 2 and 3b; 5a needs 3b, 3c
and 4; 5b needs 5a; 6 needs all. The classifier needs no later packet to be called.

## Decisions on the open points

Settled under the owner's standing delegation (decide from what Pi, Claude Code and OpenCode do; list only genuine
unknowns), each with its reason, so the packets can start. The owner can overturn any of them.

1. **Cooldown file location.** `failover_state_path` defaults to `os.UserCacheDir()/flowstate/provider-health.json`
   (the config example shows that shape), not beside the store: it is a hint, losing it is harmless, and a cache
   directory is where a disposable file belongs. The owner's router keeps its file beside its config because its
   config directory is already its state directory; this engine already separates the two.
   The key is `provider/model`, with a `provider/*` entry for
   errors that name no model (an account-wide rate limit or an auth-adjacent outage), as the router does.
2. **Retries.** `failover_retries` defaults to **Pi's 3** (base 2000 ms, cap 60000 ms) per candidate per turn. A swarm
   runs its children through the same chain, so the parallelism risk is a burst of retries against one rate-limited
   provider; the shared cooldown file, read per request (D6), is the control, since the first child to fail marks the
   candidate and the
   others skip it. A swarm-level attempt budget is deferred until a live swarm shows the burst is real.
3. **Ambient `default_provider` and `default_model`.** Left as they are in v1. They choose among providers the user
   already authenticated and are recorded in `config_sha256`; the new rule is narrower (a repository must not
   *add* a provider to a chain). The ambient exposure is recorded as a known gap, with the fix named: an
   explicit-config-only rule for those two keys, which changes existing users' behaviour and so belongs in its own
   ADR with a migration note.
4. **Named lanes.** Not in v1. The router's lanes are a naming layer over chains; the chain has to exist and be
   proven first, and a lane is then a config alias that expands to a chain.

No decision is left open for the owner. Facts **not verified** by this ADR: `quota-monitor.ts` was not read; Claude Code
and OpenCode behaviour is recalled; Windows behaviour of the rename and owner skip is reasoned from
`leaselock_windows.go`
and proven only by packet 3c's CI; the 30 s overload cooldown and the 60-minute quota default are choices, not evidence.

## Cross-links

- ADR-005 (config composition): the `failover_*` keys are flat keys under its rules and join the composition hash.
- ADR-006 (crash recovery) and ADR-002 (lifecycle): the dangling-turn scan and replay read events only; the readers
  list in section 5 says what each does with `provider.failover`; the exit-code contract (exit 3) is unchanged.
- ADR-008 (Anthropic provider): the subscription route's tool refusal is enforced at validation (D9); nothing wraps the
  `claude` binary.
- ADR-009 (delegation): children share the streamer and the root's chain; one budget pool.
- ADR-010 (compaction): overflow stays a compaction, never a failover; the window rule D12; the summary is written by
  the serving candidate, an exception to D5 recorded in section 5 (a one-line pointer in ADR-010 D5).
- ADR-013 (skills): D16 is the model for explicit-config-only keys.
- Pi's documentation: `docs/settings.md` (`retry.*`), `docs/json.md` (retry events), `docs/virtual-models.md`,
  `docs/extensions.md` (`after_provider_response`), `docs/custom-provider.md`, `docs/mcp.md`; the owner's router
  (`model-router.ts`, `router.json`, `router-health.json`, `quota-monitor.ts` was not read).
- Claude Code and OpenCode: recalled only; no documentation was available.
