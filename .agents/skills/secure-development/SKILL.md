---
name: secure-development
description: "Security checklist for FlowState changes across Go, Python, shell, web and CI, based on OWASP, CWE, Go
  security guidance and govulncheck. Use when touching input handling, files, processes, credentials, auth, HTTP,
  dependencies or the tool/skill sandbox."
---

# Secure development

Authority: no repository rule covers security yet; `docs/adr/ADR-012-*` (hooks) and
`docs/adr/ADR-013-skills-and-enforcement.md` own the sandbox decisions. Everything else here is guidance from the
sources below.

FlowState runs model-directed tools, loads skills and talks to providers, so the trust boundary is everywhere.
Pair this with `defect-hunt` for a line-by-line pass.

## Threat model first

For any new input or capability ask: who controls it (user, model, repository, network), what is the worst it can
reach (files, processes, credentials, other sessions) and what stops that. Record non-obvious answers in the PR or ADR.

## Checklist

1. **Input**: validate at the boundary (allow-list, length, type); reject rather than sanitise. Never trust model output
   as safe.
2. **Paths**: confine to a root (`os.Root`, `filepath.IsLocal`); refuse symlink escapes and `..`. No predictable temp names.
3. **Processes**: argument arrays, never a shell string; fixed environment; timeouts and context cancellation.
4. **Injection**: parameterised SQL only; contextual output encoding; no `v-html` or `html/template` bypass on untrusted
   data.
5. **Secrets**: never in source, logs, errors, URLs or test fixtures; read from env or the credential store; compare with
   `subtle.ConstantTimeCompare`; `crypto/rand` for tokens. Redact before logging.
6. **AuthN/Z**: deny by default; check authorisation on the server for every request; bind local servers to loopback.
7. **Crypto and TLS**: standard library only; no custom schemes; never `InsecureSkipVerify`.
8. **Resources**: bound body sizes, concurrency, depth and time to prevent denial of service.
9. **Errors**: fail closed; do not leak internals to clients.
10. **Dependencies**: minimal, pinned, reviewed; `go mod verify`; check new modules and npm packages' provenance and licence.
11. **CI/supply chain**: see `github-actions-ci`; pin actions by SHA, least-privilege tokens.

## Tools

```sh
govulncheck ./...            # known vulnerabilities reachable from the code
go vet ./... && make lint    # golangci-lint; gosec is not in its enable list (CI scans it separately)
go test -race ./...
```

Findings that are real vulnerabilities in a dependency or in FlowState go to the security process, not a public PR description.

## Sources (official)

- Go security best practices: <https://go.dev/doc/security/best-practices>
- govulncheck: <https://go.dev/blog/govulncheck> and <https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck>
- OWASP Top 10: <https://owasp.org/www-project-top-ten/>
- OWASP Cheat Sheet Series: <https://cheatsheetseries.owasp.org/>
- Input validation: <https://cheatsheetseries.owasp.org/cheatsheets/Input_Validation_Cheat_Sheet.html>
- Secrets management: <https://cheatsheetseries.owasp.org/cheatsheets/Secrets_Management_Cheat_Sheet.html>
- OWASP ASVS: <https://owasp.org/www-project-application-security-verification-standard/>
- OWASP Secure Coding Practices: <https://owasp.org/www-project-secure-coding-practices-quick-reference-guide/>
- OWASP threat modelling: <https://owasp.org/www-community/Threat_Modeling>
- CWE Top 25: <https://cwe.mitre.org/top25/>
- MDN web security: <https://developer.mozilla.org/en-US/docs/Web/Security>
