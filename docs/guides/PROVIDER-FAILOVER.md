# Provider failover (operator guide)

Provider failover lets one run survive a rate limit, an overload or a spent quota on its provider. The run keeps an
ordered chain of `provider/model` candidates; when the serving candidate fails before it has streamed anything, the
engine retries it, then moves to the next. The design of record is [ADR-014](../adr/ADR-014-provider-failover.md);
this guide describes what the current build does.

Failover is off unless you set a `failover_*` key in an explicit `--config` file. A run with none of the keys
behaves, and logs, exactly as it did before.

## Turning it on

This build resolves two providers: `z.ai` (also written `zai`) and `anthropic`. A chain entry naming any other
provider passes configuration checks but is skipped when the run reaches it, so it never serves.

Write the keys in a config file and pass it with `--config` on every invocation, resumes included:

```json
{
  "default_provider": "z.ai",
  "default_model": "glm-5.3",
  "failover_chain": ["anthropic/claude-sonnet-5-5", "z.ai/glm-5.3-flash"],
  "failover_retries": 3,
  "failover_base_delay_ms": 2000,
  "failover_max_delay_ms": 60000,
  "failover_cooldown_seconds": 300,
  "failover_quota_cooldown_minutes": 60,
  "failover_state_path": "/home/user/.cache/flowstate/provider-health.json"
}
```

```sh
flowstate session new --task "Say hello" --config failover.json
flowstate session run <id> --config failover.json
```

The chain is the session's own identity (its `--provider` and `--model`, else `default_provider` and
`default_model`) followed by `failover_chain`. A repeated candidate is dropped. Each candidate authenticates with its
own existing means; nothing is forwarded from one provider to another.

### Keys and defaults

| Key | Default | Rule |
| --- | --- | --- |
| `failover_chain` | none | List of `provider/model`, split at the first `/`; both parts non-empty |
| `failover_retries` | 3 | Retries on one candidate before it fails over; at least 0 |
| `failover_base_delay_ms` | 2000 | First backoff ceiling; at least 1 |
| `failover_max_delay_ms` | 60000 | Backoff cap, and the longest `Retry-After` that is waited for; not below the base |
| `failover_cooldown_seconds` | 300 | Cooldown of a rate-limited candidate with no `Retry-After`; at least 1 |
| `failover_quota_cooldown_minutes` | 60 | Cooldown of a quota failure with no `Retry-After`; at least 1 |
| `failover_state_path` | user cache directory, see [The cooldown file](#the-cooldown-file) | Absolute path |

Unset keys take their default one by one. A configured `0` is not the same as unset: `"failover_retries": 0` means
no retry. With tuning keys and no chain there is one candidate, so you get same-provider retry alone.

### Where the keys may be set

- **Explicit `--config` only.** A chain decides which third party receives your prompts, files and tool results, so a
  `./flowstate.json` found in the working directory that names any `failover_*` key, in any letter case, is refused
  with `config_invalid` (exit 4) naming the key. There is no `--failover` flag and no environment variable.
- **Strict decode.** An unknown key, a wrong type, an entry that is not `provider/model`, a number below its minimum, a
  `failover_max_delay_ms` below `failover_base_delay_ms` and a relative `failover_state_path` are each
  `config_invalid`.
- **Surfaces.** `session` (every subcommand), `serve` and `swarm run --execute` accept every key, the chain included.
  The top-level `replay`, `skills` and `store info` commands refuse every `failover_*` key with `config_invalid`.
- **The hash.** The keys join the composition hash when set, with the chain in order.

## Pinning a run

`--provider` or `--model` on the command line is "exactly this": the run gets a one-candidate chain and does not fail
over. `--model` alone also drops the chain. The tuning keys still apply, so a pinned run retries on its own
candidate. The chain is dropped from the composition hash too. A pin also skips the subscription-route and
context-window checks below.

A pin is not stored on the session. A session created with a pin and resumed under a config with a chain becomes
chained; the log records that (see [Events](#events)).

## What counts as a failure

Each adapter classifies a failure from its evidence (the HTTP status, the provider's code, the error type of an
in-stream event). The engine never matches error text.

| Class | Typical evidence | Same candidate | Then | Cooldown |
| --- | --- | --- | --- | --- |
| `rate_limit` | 429; in-stream `rate_limit_error`; z.ai `1302` | retried | fail over | `Retry-After`, else `failover_cooldown_seconds` |
| `quota` | 402; a 429 with z.ai code `1113` | none | fail over | `Retry-After`, else `failover_quota_cooldown_minutes` |
| `overloaded` | 500, 502, 503, 504, 529; in-stream `overloaded_error` | retried | fail over | fixed 30 seconds |
| `transport` | connect error, reset, net timeout, 408, a cut stream, a stream closed with no event | retried | fail over | none |
| `auth` | 401, 403, not signed in | none | fail over | this run only |
| `context_overflow` | the provider says the prompt does not fit | none | compaction, never a hop | none |
| `invalid_request` | 400, 404, 413, 422 | none | terminal | none |
| `unclassified` | anything an adapter cannot evidence (409, 405, 501 and the like) | none | terminal | none |

Notes:

- A failure with no class is terminal. It is never guessed into one.
- z.ai `1113` is ambiguous between a drained balance and a coding-plan key sent to the general endpoint. It is `quota`
  and fails over at once, but it is never written to the cooldown file, so a configuration mistake cannot park
  `z.ai/*`.
- A `quota` failure the adapter marks persistent cools the whole provider (`provider/*`); every other class cools the
  candidate alone.
- A cancellation or deadline of the run's own context is terminal (`session_cancelled`), never `transport`.
- A z.ai OpenAI-style stream that ends without `[DONE]` is `transport`.

### Retry and backoff

For `rate_limit`, `overloaded` and `transport` the engine retries the same candidate up to `failover_retries` times.
The wait before a retry is:

- the `Retry-After` header when the provider sent one (seconds or an HTTP date, clamped to one hour), and the
  candidate fails over at once if that wait is longer than `failover_max_delay_ms`;
- otherwise a random delay between 0 and `min(failover_max_delay_ms, failover_base_delay_ms * 2^attempt)` (full
  jitter), so parallel children do not retry in step.

A cancel during the wait ends the run `session_cancelled` and clears no cooldown. `quota` and `auth` do not retry.
When every candidate has failed, the run ends with `provider_error` (exit 3).

## Failover happens only before the first event

A switch or retry happens only while no event of the attempt has reached the loop. The loop records each streamed
text event as it arrives, so after the first event a failure is terminal exactly as without failover: the session is
marked `failed`, the unfinished deltas stay in the log, and `session run` will not resume a failed session. One 529
in the middle of a long tool session therefore ends it. This is the known cost of the rule (ADR-014 D5).

Tool calls run only after a turn has ended, and an executed tool is never run twice.

Once a request has failed over, the next request starts on the serving candidate, not the head, until that candidate
fails or begins cooling. A switch loses the provider's prompt cache for the next request.

## The cooldown file

Candidates that failed are remembered in a small JSON file shared by every run of the user, so a parallel child or a
later run does not repeat a retry burst against a provider that is known to be limited.

- **Location.** `failover_state_path`, else `flowstate/provider-health.json` under the user cache directory
  (`os.UserCacheDir`, for example `~/.cache`). Beside it, `<path>.lock` is the advisory lock file.
- **Format.** A flat JSON object of Unix milliseconds, `{"z.ai/glm-5.3": 1796000000000, "z.ai/*": 1796000300000}`:
  names and expiry times only, never an error message, header or key. `provider/*` entries cool a whole provider.
- **Mechanics.** The file is read before every provider request. A candidate is marked at its first classified
  error, before its retries. A success clears the candidate's entry and its `provider/*` entry. Writers take the lock,
  merge by the later expiry, write a temporary file in the same directory created exclusively and renamed over the
  file (once more if the first rename fails). The wait for the lock is bounded at 200 ms; after that the write is
  skipped, because a missed cooldown only loses a hint.
- **Permissions (Unix).** The directory is created `0700` and the file `0600`.
- **Trust.** The file is a hint and is never trusted. A missing or corrupt file means nothing is cooling. A symbolic
  link, a file that is not regular, a file over 64 KiB, a file not owned by you and a file swapped while it is opened
  are refused. An existing directory that is not owned by you or is writable by group or others (Unix) makes the
  whole file untrusted for reads and writes. Every expiry is clamped to `now` plus the longest configured cooldown, so
  a far-future entry cannot park a candidate. On Windows the owner check is skipped; the other checks run.
- **Fallback.** When the file is untrusted, or the user cache directory is unavailable, the run keeps its cooldowns in
  memory for that run only and prints one stderr line: `flowstate: failover cooldown file not used: <reason>`. The run
  does not fail.
- **Auth** failures and failures an adapter marks run-local are never written.

When every candidate is cooling, the one that expires first is tried anyway. The file never locks you out, and it is
never read by replay or by `session doctor`.

## Where a run starts

At the start of a run or resume the engine reads the cooldown file and starts on the first candidate that is not
cooling, or, when all are cooling, the one that expires first. A resumed run does not inherit the old run's serving
candidate: it begins at the head again if the head is no longer cooling. When the starting candidate differs from the
one the log last recorded, the run appends a `provider.failover` event with reason `cooling` or `resume`.

## Events

A run with no `failover_*` key writes none of these. A run with only tuning keys and no chain writes no
`provider.chain` or `provider.failover` either.

| Event | When | Payload |
| --- | --- | --- |
| `provider.failover` | the serving candidate changes | `from`, `to` (`provider/model`), `reason`, `code`, `attempt` |
| `provider.chain` | a run starts and the chain differs from the last recorded one | `sha256`, `pinned` |
| `provider.error` | every candidate failed, or an error came after the first event | `error`, `terminal: true`, and `attempts` when requests failed |

- `reason` is a class from the table above, or `cooling` or `resume` for a start or sticky-candidate move. `code` is
  the HTTP status as text, or empty. `attempt` is the number of requests already made on `from`.
- `sha256` is the SHA-256 of the ordered `provider/model` list, one per line; a pin is a list of one. It is written
  only for a config with a chain or a log that already holds a `provider.chain`. A resume whose config dropped the
  keys writes one with an empty `sha256`, so the removal stays in the audit trail. Resume proceeds under a changed
  digest; the event records it.
- Each `attempts` entry has `provider`, `model`, `class`, `code`, `attempt` and `duration_ms`, for example:

```json
{"type":"provider.failover","payload":{"from":"z.ai/glm-5.3","to":"anthropic/claude-sonnet-5-5",
 "reason":"rate_limit","code":"429","attempt":4}}
```

None of the three carries a response body, a header, a credential or the state path. Retries leave no event of their
own; the `attempts` list is the record of them. Replay reads events only and never asks a provider.

`session doctor <id>` adds `served_by` for a session that failed over: each candidate with the assistant turns it
served and the usage of those turns, `candidate`, `turns`, `usage_turns`, `input_tokens`, `output_tokens`,
`cache_read_tokens` and `cache_write_tokens`. It is derived from the log and ignores the cooldown file.

## Swarms, serve and children

- **Children** share the root's chain. A child profile `model` replaces the model of candidate 0 for that child only;
  the fallbacks keep their models. A child never gets its own chain, and a profile cannot set one. The serving
  candidate is per session: one child's switch never reaches a sibling's log. Cooldowns are shared through the file,
  so a sibling's rate limit is seen on the next request.
- **Budget.** The loop reserves once per provider request; retries and hops inside the request reserve nothing more.
- **`serve`.** The chain comes from the server's `--config`. A run request body that carries any `failover_*` key is
  refused `400 usage`. The subscription-route rule below is judged per request, after the request's defaults, and a
  refusal answers `400 config_invalid`.

## The Anthropic subscription route

The subscription route (`anthropic` with `FLOWSTATE_ANTHROPIC_AUTH` unset or `oauth`) runs only your own `claude`
binary and refuses tools. Failover does not route around that:

- A chain with a subscription-route candidate is `config_invalid`, before any request, for a run with a tool surface
  (`--allow`, `--allow-file`, `--workdir`, `--agents`, `--max-turns`, or a config allowlist) and for every swarm
  run. The error names the candidate.
- It stays valid as the head or a fallback of a text-only run, and failing over out of it (not signed in) is allowed.
- The way to use Anthropic in a tool run or swarm chain is `FLOWSTATE_ANTHROPIC_AUTH=api_key` with
  `ANTHROPIC_API_KEY`. Under the default route the example above is refused for every tool run. Failover never sets
  these variables and never copies a credential between adapters.

## Context windows

A candidate whose context window is smaller than the head's, or unknown while the head's is known, is
`config_invalid`, because compaction works from the head's window. The windows come from the built-in model table; a
model that is not in it needs `compaction.context_window` set, which applies to every candidate and turns the
comparison off. A child whose replaced model has a larger window than a fallback is
refused for that child.

Compaction summarises on the serving candidate after a failover, and `context.compacted` records the model that
wrote the summary. `session compact` stays undecorated, so a manual summary never fails over, but it uses the last
recorded serving candidate rather than the exhausted head.

## Not in v1

- Ordering by latency, cost or model quality, and load balancing across candidates.
- Failover in the middle of a turn.
- Reading quota or usage from a provider.
- Per-profile chains, named lanes and a `--failover` flag.
- Resuming a session that failed on a provider error.
- A chain in the ambient `flowstate.json`.
