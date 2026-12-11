---
name: Bug report
about: Something in APKd does not work as documented
title: ""
labels: bug
assignees: ""
---

<!--
Security vulnerabilities: do NOT open a public issue. Report them privately
as described in SECURITY.md (Security tab -> Report a vulnerability).

Before you paste any output, remove secrets: auth tokens, cookies, API keys,
GSF / Android device ids, consistency or device config tokens, and signed
CDN URLs. `apkd -v` redacts these, but check anyway.
-->

## What happened

## What you expected

## How to reproduce

Command or API request (redacted):

```
apkd -download <package> ...
```

## Output

```
(paste redacted output here)
```

## Environment

- APKd version (`apkd -version`):
- Installed with: go install / release binary / built from source
- OS and architecture:
- Go version (if built from source):
- Device options used (`-abi`, `-sdk`, `-dpi`, `-vc`), if any:

## Checklist

- [ ] I removed all tokens, cookies, API keys, device ids and CDN URLs.
- [ ] This is not a security vulnerability (those go to SECURITY.md).
- [ ] The app is free and publicly listed on Google Play.
