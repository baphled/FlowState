---
id: adr-index-go-cli
title: ADR Index — Go CLI
type: adr-index
status: current
adr_group: Go CLI
created: 2026-11-18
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
  - flowstate/cli
  - flowstate/adr
  - timeline/november-2026
aliases:
  - Go CLI ADR Index
  - docs/adr Index
---

# ADR Index — Go CLI

The Go CLI's architecture decision records, in the vault template. The prototype-scale ADR corpus lives in the
  Obsidian vault (`Architecture/ADR/`); the mapping from vault ADRs to Go CLI implementation status is in [[ADR -
  Vault-to-Go-CLI Comparison]].

## Accepted

| # | ADR | Decision in one line |
|---|---|---|
| 001 | [[ADR - Owning-Layer Boundary: CLI Wires Application Only]] | cmd/flowstate wires internal/app (and, by the ADR-007 amendment, internal/server); whole-file gate and depguard enforce it |
| 002 | [[ADR - Session Run Lifecycle]] | Five-status machine; ordered phases; fresh budget on resume; exit-code contract |
| 003 | [[ADR - Schema Validation of JSON Output]] | Hand-authored schemas/cli.json; e2e validation via santhosh-tekuri/jsonschema |
| 004 | [[ADR - Merge Trailer Policy]] | Single Project-Metadata trailer; (#N) subject; make merge-pr is the only merge path |
| 005 | [[ADR - Config-Driven Session Composition]] | flowstate.json defaults; flags override; SHA-256 composition pin; secret keys rejected pre-decode |
| 006 | [[ADR - Crash-Recovery Detection and Recovery]] | Run-activity gate + dangling-turn scan; idempotent session.interrupted append; Alternative B (leases) superseded by ADR-011 |
| 007 | [[ADR - Transport Adapter Packages]] | internal/server classified as transport adapter; cmd allowlist app+config+server; net/http subtree banned from cmd |
| 008 | [[ADR - Anthropic Provider]] | anthropic provider (OAuth route) runs the user's own unmodified `claude` binary headless; API key to follow; no credentials handled by FlowState |
| 009 | [[ADR - Delegation to Child Agents]] | delegation is a model-called `delegate` tool with markdown agent profiles, isolated child sessions and final-message results; no engine scheduler |
| 010 | [[ADR - Context Management and Compaction]] | compaction is an appended `context.compacted` event (summary, first kept seq); replay rebuilds from the last one; trigger on provider-reported context over window minus max(reserve, output); log never rewritten |
| 011 | [[ADR - Session Lease Ownership and Liveness]] | every log writer holds a per-run-owner exec lease; a lease is taken over only when a kernel-released lock file shows its holder, on the same machine, dead; unjudgeable rows are refused until `session unlock --force`; recovery runs only after ownership |
| 012 | [[ADR - Lifecycle Hooks and System One Decisions]] | a closed, versioned list of engine hook points; argv command hooks and local System One decision hooks; allow, deny, rewrite arguments, add fenced context; every invocation recorded and replayed as data, never re-run; project hooks only on `--hooks project\|both`; fail-closed by default for gates |
| 013 | [[ADR - Skills and Their Enforcement]] | Agent Skills directories loaded through a confined `skill.load` tool, offered per profile in a bounded request-time block; `requires_skills` is checked by the engine against a `skill.loaded` log event; skill files are never executed |
| 014 | [[ADR - Provider Failover]] | proposed: ordered `provider/model` chain from explicit config only (never the ambient file); classified errors, bounded jittered retry then switch, only before the first stream event; `provider.failover` event, cooldown file as a hint, replay never re-asks; the subscription route is refused with tools at validation |

## Reading order

New contributors: 001 → 002 → 005 covers the layering, runtime, and configuration model. Reviewers: 004 covers the
  merge evidence chain. Operators: 006 covers crash semantics.

## Vault relationship

The vault corpus (78 ADRs — 37 accepted, 22 proposed, 19 superseded) documents the prototype architecture. This
  index's fourteen ADRs are the greenfield Go CLI's own decisions, written in the same template and cross-linked to their
  vault ancestors. Where a vault ADR is superseded (TUI-era patterns), it has no Go CLI descendant; where it is
  accepted and carried forward, the Go CLI ADR cites it under Cross-links.
