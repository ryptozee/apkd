# Security policy

## Reporting a vulnerability

Please report vulnerabilities **privately** through GitHub Security
Advisories:

1. Open the repository's **Security** tab.
2. Click **Report a vulnerability**.
3. Describe the issue, how to reproduce it, and its impact.

Do **not** open a public issue, pull request or discussion for a security
problem. We will acknowledge your report, keep you informed while we work on
a fix, and credit you in the advisory unless you prefer otherwise.

Do not include live secrets in your report: tokens, cookies, API keys,
device (GSF) ids or signed CDN URLs. Redact them. If a secret matters to the
report, describe it instead of pasting it.

## Supported versions

Security fixes go into the latest release and the default branch.

## Scope

In scope, for example:

- the HTTP API: API key handling, rate limiting, client IP and
  `X-Forwarded-For` handling, input validation, resource exhaustion and
  denial of service;
- leaks of session tokens, device ids, API keys or signed CDN URLs through
  responses, errors or logs;
- integrity: any way to make APKd save or serve a file that does not match
  the SHA-256 reported by Google Play, or write outside the chosen
  directory;
- the command-line tool's handling of untrusted data from the network;
- the build, release and CI configuration in this repository.

Out of scope:

- vulnerabilities in Google Play, its CDN or the apps you download (report
  those to Google or to the app's developer);
- Google changing or restricting the undocumented endpoint APKd uses;
- load against a deployment that is within its documented, configured rate
  limits;
- issues that need an already compromised host or a malicious operator.
