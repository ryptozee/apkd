# Contributing to APKd

Thanks for helping. APKd is a tool for authorised mobile app security
research, so correctness, verifiability and not leaking secrets matter more
than features. Please read this page before you open a pull request.

By taking part you agree to follow the [Code of Conduct](CODE_OF_CONDUCT.md).
Security problems go to [SECURITY.md](SECURITY.md), not to public issues.

## Getting started

You need Go 1.24 or newer and `make`.

```sh
git clone https://github.com/ryptozee/apkd.git
cd apkd
make help
make test-race
```

## Test-driven development (strict)

Every change in behaviour starts with a test that fails.

1. Write a test that shows the bug or describes the new behaviour.
2. Run it and watch it fail for the reason you expect.
3. Write the smallest change that makes it pass.
4. Refactor with the tests green.

A pull request that fixes a bug must contain the test that failed before the
fix. Reviewers may check out the test alone to confirm it fails.

### Hermetic tests

`make test` and `make test-race` must run without network access and give
the same result every time.

- Put every network boundary behind an interface and test it with
  `net/http/httptest` servers.
- Use the recorded Play responses in `testdata/fixtures/` instead of talking
  to Google. New fixtures must be scrubbed of secrets (see below).
- Inject time. Use a fake clock rather than `time.Sleep` or the wall clock,
  so tests of expiry, rotation and backoff are fast and deterministic.
- Do not depend on test order, global state or the local machine.

### Live tests

Tests that talk to the real Google Play are opt-in. They need both the
`live` build tag and `APKD_LIVE=1`:

```sh
make test-live      # APKD_LIVE=1 go test -tags live ./...
```

Start each live test file with `//go:build live`. Live tests never run in CI.
Run them sparingly: they use Google's servers and are subject to its rate
limits.

## No secrets, anywhere

Never put any of the following into code, comments, logs, test fixtures,
commit messages, issues or pull requests:

- auth tokens, AAS tokens, bearer tokens or cookies;
- device check-in data: GSF / Android ids, consistency tokens, device config
  tokens;
- signed CDN download URLs;
- API keys, `.env` files or personal account details.

Code that logs or returns errors must redact these values. If you record a
new fixture, replace every such value with an obvious placeholder before you
commit it. If you paste output into an issue, redact it first.

## Before you push

```sh
gofmt -l .          # must print nothing
go vet ./...
go test -race ./...
```

`make lint` runs the first two and `make test-race` the last. CI runs the
same checks, plus `govulncheck` (`make vuln`) and cross-builds for Linux,
macOS and Windows.

## Code style

- Format with `gofmt`. Keep dependencies to a minimum; discuss any new
  module in an issue first.
- Comments and documentation are for users and contributors: explain why,
  not what.
- Start every new Go file with an SPDX licence header:

  ```go
  // SPDX-License-Identifier: GPL-3.0-or-later
  ```

## Licence

APKd is licensed under GPL-3.0-or-later. By submitting a contribution you
agree that it is licensed under the same terms. A Developer Certificate of
Origin sign-off is not required.

If you bring in code or data from another project, it must be compatible
with GPL-3.0-or-later. Say where it came from in the pull request and credit
it in the README.

## Pull requests

- Keep each pull request focused on one change.
- Describe what changed and why, and link the issue if there is one.
- Fill in the checklist in the pull request template.
