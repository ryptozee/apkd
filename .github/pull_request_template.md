## What and why

<!-- What does this change do, and why? Link the issue if there is one. -->

## Checklist

- [ ] Tests added first: a failing test was written before the fix or feature, and it now passes.
- [ ] `gofmt -l .` prints nothing.
- [ ] `go vet ./...` passes.
- [ ] `go test -race ./...` passes (hermetic; no network).
- [ ] No secrets: no tokens, cookies, API keys, GSF / device ids or CDN URLs in code, logs, fixtures, commits or this description.
- [ ] New Go files start with `// SPDX-License-Identifier: GPL-3.0-or-later`.
- [ ] Documentation (README, OpenAPI spec) updated if behaviour changed.
