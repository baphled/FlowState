---
name: code-review
description: "Review a FlowState change (or prepare your own for review) against Google's engineering practices and the
  repository's evidence rules - design, correctness, tests, security, docs and PR scope. Use when reviewing a diff or
  before opening a PR."
---

# Code review

Authority: `docs/development/DELIVERY-PROCESS.md`, `docs/development/REVIEW-DISPATCH.md`,
`docs/development/REVIEW-HANDOFF.md`,
`rules/REVIEW_SIGNATURE.md` and the Dropbox
`REVIEW-AND-EVIDENCE-INTEGRITY.md`. A reviewer is independent of the implementer. Never write, sign or synthesise a review
record by hand.

## The standard

Approve when the change definitely improves overall code health, even if not perfect. Block on correctness, security,
contract violations, missing failure coverage or unreviewable size. Mark preferences "Nit:" and do not block on them.

## What to look for (in order)

1. **Design**: fits the layering and owning package? Right abstraction, no speculative generality?
2. **Functionality**: does it do what the packet says, including edge cases, cancellation, concurrency, error paths?
3. **Complexity**: can a reader follow it? Is anything over-built?
4. **Tests**: written first, one expectation per spec, fail without the change, cover failures; not weakened to pass.
5. **Security**: run `secure-development` and `defect-hunt` on every changed line.
6. **Naming, comments, docs**: contracts documented; guides, ADRs and examples updated; links valid.
7. **Scope**: one outcome, within budget, no unrelated edits, Conventional Commit subject.
8. **Evidence**: every claim of "passed" has command output or file:line behind it, on the exact head SHA.

## How to review

- Read the packet and plan first, then the tests, then the implementation. Review every line, plus surrounding context.
- Run the narrowest checks yourself on the exact head. Re-query checks and open threads before concluding.
- Comments say *what* and *why*, offer a fix or question, and are civil and specific. Every thread is answered by a fix
  or a
  reason, confirmed and resolved (bot reviewers included).
- After a rebase or amend, the exact head needs re-review; prove an unchanged patch with the patch-id, otherwise
  review again.

## As the author

Keep the PR small, describe intent and risks, link the packet, self-review the diff first, run the gates, respond to
every comment.

## Sources (official)

- Google eng-practices, reviewer guide: <https://google.github.io/eng-practices/review/reviewer/>
- The standard of code review: <https://google.github.io/eng-practices/review/reviewer/standard.html>
- What to look for: <https://google.github.io/eng-practices/review/reviewer/looking-for.html>
- Developer guide (authors): <https://google.github.io/eng-practices/review/developer/>
- Small changes: <https://google.github.io/eng-practices/review/developer/small-cls.html>
- Go Code Review Comments: <https://go.dev/wiki/CodeReviewComments>
- OWASP Web Security Testing Guide: <https://owasp.org/www-project-web-security-testing-guide/>
