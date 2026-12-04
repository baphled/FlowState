---
name: planning-and-design
description: "Plan FlowState work before building it - research, scope into PR-sized packets, record decisions as ADRs
  and threat-check the design. Use when a task is non-trivial, spans packages, or needs a design decision."
---

# Planning and design

Authority: Dropbox `/FlowState/Dev/governance/PLANNING-PIPELINE.md` and `RESEARCH-AND-PLAN-ADMISSION.md`. A plan, its packets,
a packet record and a signed approval come before implementation. Read them; do not work from memory.

## Steps

1. **Read first**: `AGENTS.md`, the relevant `rules/`, ADRs in `docs/adr/` and the code (`graphify report`/`query`, then
   read).
   Prefer the code when docs disagree, and say so.
2. **State the outcome** in one sentence and the acceptance behaviours as Ginkgo-style specs ("Given..., it...").
3. **Research with official sources** (language specs, vendor docs, standards). Record URL, date and what you verified;
   mark anything recalled rather than read as unverified.
4. **Options and trade-offs**: at least two, including do-nothing; name the reversibility and the riskiest assumption.
5. **Slice vertically** into packets that each fit the PR budget (see `code-quality`), each tested and usable alone,
   ordered so prerequisites (refactors, ports) land first. Estimate lines and paths before delegating.
6. **Design checks**: layering (ADR-001), consumer-owned ports, failure and cancellation behaviour, observability,
   migration/compatibility, and a threat note (`secure-development`).
7. **Record decisions** as an ADR (context, decision, consequences, status) when the choice is hard to reverse.
8. **Plan review** by a separate reviewer (`plan-reviewer`) before work starts; one PR open at a time.

## Plan template

```text
Outcome:        <one sentence>
Non-goals:      <what is excluded>
Evidence:       <files read, sources with URLs, commands run>
Options:        A / B / do nothing, with trade-offs
Packets:        1..n, each: outcome, paths, est. lines (within the tier for its commit type, docs/development/PR-BUDGETS.md), specs, gate commands
Risks/unknowns: <and how each is retired>
Done when:      <observable checks>
```

## Sources (official)

- Architecture Decision Records: <https://adr.github.io/>
- OWASP threat modelling: <https://owasp.org/www-community/Threat_Modeling>
- Agent Skills specification: <https://agentskills.io/specification>
- Google engineering practices, small changes: <https://google.github.io/eng-practices/review/developer/small-cls.html>
- Go module layout: <https://go.dev/doc/modules/layout>
