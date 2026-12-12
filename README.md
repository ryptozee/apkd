# APKd

APKd is an independent, open-source tool for **authorised mobile app security
research**. It downloads free Google Play apps, as a single APK or a split
bundle, directly from Google Play and checks every APK against the SHA-256
that Play reports.

- **Original files.** You get the Google-signed APKs that Play serves to a
  real device, ready for jadx, apktool, MobSF or Frida.
- **Verified.** Each APK's SHA-256 is checked against Play's delivery data.
  A mismatch or a broken transfer leaves no file behind.
- **No account needed.** APKd uses Play's anonymous device lane. You do not
  need a Google account, a token or any third-party service.
- **Two ways to use it.** There is a command-line downloader
  (`apkd -download <link>`) and a small HTTP API you can host yourself.

> APKd is not affiliated with, endorsed by or sponsored by Google.
> Use it only for apps you are authorised to analyse. See
> [Responsible use](#responsible-use).

## Contents

- [Install](#install)
- [Command line](#command-line)
- [Self-hosted HTTP API](#self-hosted-http-api)
- [How it works](#how-it-works)
- [Limitations](#limitations)
- [Responsible use](#responsible-use)
- [Disclaimer](#disclaimer)
- [Licence and credits](#licence-and-credits)
- [Development](#development)

## Install

### With Go

You need Go 1.24 or newer.

```sh
go install github.com/ryptozee/apkd/cmd/apkd@latest
```

The binary is installed to `$(go env GOPATH)/bin`, usually `~/go/bin`.
Make sure that directory is on your `PATH`:

```sh
export PATH="$PATH:$(go env GOPATH)/bin"
apkd -version
```

### Without Go

Prebuilt binaries for Linux, macOS and Windows (amd64 and arm64) are published
on the project's [GitHub Releases](https://github.com/ryptozee/apkd/releases)
page for every release from v0.1.2 on. Each archive contains the `apkd`
binary, this README and the licence. Check the archive against
`checksums.txt` before you use it, and optionally confirm with the GitHub CLI
that it was built by this repository's release workflow from the release tag:

```sh
sha256sum -c checksums.txt --ignore-missing
gh attestation verify apkd_0.1.2_linux_amd64.tar.gz --repo ryptozee/apkd
```

On macOS, a binary downloaded with a browser is quarantined by Gatekeeper,
because it is not notarised. Clear the flag after checking it:
`xattr -d com.apple.quarantine apkd`.

### From source

```sh
git clone https://github.com/ryptozee/apkd.git
cd apkd
make build          # -> bin/apkd
```

## Command line

```
apkd -download <link> [-dir <path>] [-abi <abi>] [-sdk <level>] [-dpi <density>] [-vc <versionCode>] [-v]
apkd -version
apkd -h
```

`<link>` is a Google Play link such as
`https://play.google.com/store/apps/details?id=com.example.app`, or just the
package name `com.example.app`.

| flag | meaning |
|---|---|
| `-download <link>` | download one app and exit |
| `-dir <path>` | directory to save into (created if missing; default: current directory) |
| `-abi <abi>` | device ABI: `arm64-v8a`, `armeabi-v7a`, `x86` or `x86_64` |
| `-sdk <level>` | Android API level of the device, `21` to `40` |
| `-dpi <density>` | screen density: `ldpi`, `mdpi`, `tvdpi`, `hdpi`, `xhdpi`, `xxhdpi` or `xxxhdpi` |
| `-vc <versionCode>` | request a specific version code instead of the latest |
| `-v` | log each Google Play step and CDN fetch (status, timing, bytes) to stderr |
| `-version` | print the APKd version and exit |

### Examples

```sh
# Save the latest version into the current directory
apkd -download "https://play.google.com/store/apps/details?id=com.example.app"

# Use a package name and save somewhere else
apkd -download com.example.app -dir ~/research/apks

# Ask for the files a 32-bit ARM, Android 10, xhdpi device would get
apkd -download com.example.app -abi armeabi-v7a -sdk 29 -dpi xhdpi

# Ask for a specific version code, with verbose output
apkd -download com.example.app -vc 123456 -v

# Print the version
apkd -version
```

Device flags are only valid with `-download`; the HTTP API takes the same
values per request. Invalid values are rejected before any network call.

`-v` prints one line per step (device check-in, device config upload,
details, delivery, then each CDN file) with its status and timing. It never
prints tokens, cookies, device ids, request headers, query strings or
download URLs; a test enforces this.

`-version` prints the version set at build time with
`-ldflags "-X main.version=v1.2.3"`. Without it, a `go install
github.com/ryptozee/apkd/cmd/apkd@v0.1.0` build reports `v0.1.0` from the
module's build information.

### Device options

`-abi`, `-dpi` and `-sdk` describe the device APKd presents to Play, and Play
picks the config splits to match. For example, `-abi armeabi-v7a -dpi xhdpi`
gives `split_config.armeabi_v7a.apk` and `split_config.xhdpi.apk`, and
`-abi x86_64` gives `split_config.x86_64.apk` (useful for emulators). Only the
device's native ABI list changes; it is still presented as the same phone. If
an app ships no build for the requested ABI, for example no 32-bit `x86`
build, Play reports it as unavailable (exit code 1, or HTTP 422).

### Older versions

With `-vc`, Play's anonymous lane serves recent older versions, typically a
few releases back. Very old or nonexistent version codes are refused, and
APKd reports them as not found (an error in the CLI, HTTP 404 in the API).
Play gives the same answer for "no such version" and "this device cannot
run this version", so a not-found result may also mean the version needs a
different `-abi` or `-sdk`.

### Output

APKd saves `<package>_<versionCode>.apk` for a single-APK app, or
`<package>_<versionCode>.apks` (a zip of the base and split APKs, plus any
OBB expansion files) for a split app.

Every file is hashed as it is written. When Google Play reports a SHA-256
for a file (it does for APKs), a mismatch aborts the download. The
download is written to a temporary name and renamed only when it is complete
and verified, so a failed or tampered download leaves nothing behind.

APKd then reports who signed the app, read from the APK Signing Block
(schemes v2, v3 and v3.1, the ones Android checks on install):

```
signed by: CN=Release Engineering,OU=Release Engineering,O=Mozilla Corporation,L=Mountain View,ST=California,C=US (v3), certificate SHA-256 a78b62a5165b4494b2fead9e76a280d22d937fee6251aece599446b2ea319b04
```

Compare the certificate SHA-256 with the one the developer publishes, or with
earlier versions, to confirm the app really comes from them. If the split
APKs are not all signed with the base APK's certificates, which Android would
refuse to install, APKd keeps the download but exits with an error. APKd
reads the certificates; it does not re-verify the signatures, since every APK
already matched the SHA-256 Google Play delivered. Apps signed only with the
old JAR scheme (v1) show `signed by: unknown`.

Progress goes to stderr, and only the saved path goes to stdout, so this
works in scripts:

```sh
apk=$(apkd -download com.example.app -dir ./apks)
```

### Provenance manifest

Next to each download APKd writes a manifest named after it with `.json`
added, for example `com.example.app_123456.apks.json`. It is written only
after the download has been verified, and records:

- `manifestVersion`, `package`, `versionCode`, `versionName`, `title`,
  `developer` and `format` (`apk` or `apks`);
- `signer`: the signature `scheme` (`v3.1`, `v3` or `v2`) and the
  `certificates`, each with the `sha256` of the DER certificate and its
  `subject`. It is left out if the APKs have no v2/v3 signing block or do
  not all agree;
- `device`: the `profile`, `abi` list, `sdk` and `density` (dpi) Google Play
  was shown;
- `downloadedAt` (UTC, RFC 3339) and `apkdVersion`;
- `files`: for each file its `name`, `type` (`base`, `split` or `obb`), the
  `size` and `sha256` of the bytes written, and for APKs their own `signer`.

It contains no URLs, cookies or request headers. New fields may be added;
`manifestVersion` changes only for incompatible changes.

```json
{
  "manifestVersion": 1,
  "package": "com.example.app",
  "versionCode": 123456,
  "versionName": "1.2.3",
  "title": "Example",
  "developer": "Example Inc.",
  "format": "apks",
  "signer": {
    "scheme": "v3",
    "certificates": [
      { "sha256": "9f3c…", "subject": "CN=Example Inc.,O=Example Inc.,C=US" }
    ]
  },
  "device": { "profile": "px_9a", "abi": ["arm64-v8a"], "sdk": 35, "density": 420 },
  "downloadedAt": "2026-12-10T09:30:15Z",
  "apkdVersion": "v0.2.0",
  "files": [
    { "name": "base.apk", "type": "base", "size": 21734567, "sha256": "…",
      "signer": { "scheme": "v3", "certificates": [ { "sha256": "9f3c…", "subject": "…" } ] } },
    { "name": "split_config.arm64_v8a.apk", "type": "split", "size": 51234, "sha256": "…",
      "signer": { "scheme": "v3", "certificates": [ { "sha256": "9f3c…", "subject": "…" } ] } }
  ]
}
```

Keep it with the download so you can show later exactly what you analysed
and where it came from.

## Self-hosted HTTP API

Running `apkd` without `-download` starts the HTTP API. By default it listens
on `127.0.0.1:8080` (localhost only). Use `-addr` or `APKD_ADDR` to change it.

```sh
apkd                                          # 127.0.0.1:8080
apkd -addr 127.0.0.1:9090                     # another port
APKD_ADDR=:9090 apkd -keys-file keys.txt      # all interfaces, with API keys
apkd -h                                       # every flag
```

With the source tree, `make run ARGS='...'` builds and runs it in one step.

### Endpoints

The full specification is the OpenAPI 3 document in
[`api/openapi.json`](api/openapi.json). A running server also serves it at
`/openapi.json`.

| method and path | purpose |
|---|---|
| `GET /api/info` | resolve an app and describe its files (JSON) |
| `GET /api/download` | stream the app: `.apk`, or `.apks` zip for split apps |
| `GET /healthz` | liveness check, returns `{"status":"ok"}` |
| `GET /openapi.json` | the OpenAPI spec |

Query parameters for `/api/info` and `/api/download`:

| parameter | required | values |
|---|---|---|
| `url` | yes | Google Play link or package name |
| `abi` | no | `arm64-v8a`, `armeabi-v7a`, `x86`, `x86_64` |
| `sdk` | no | `21` to `40` |
| `dpi` | no | `ldpi`, `mdpi`, `tvdpi`, `hdpi`, `xhdpi`, `xxhdpi`, `xxxhdpi` |
| `vc` | no | version code |

`/api/info` returns `package`, `title`, `developer`, `versionName`,
`versionCode`, `minSdk`, `format` (`apk` or `apks`), a `download` link,
`device` (the `profile`, `abi`, `sdk` and `density` Google Play was shown,
the same object as in the manifest), and `files`, each with `name`, `type`
(`base`, `split` or `obb`), `size` and `sha256`.

`/api/download` returns `application/vnd.android.package-archive` for a single
APK, or a streamed `application/zip` named `<package>_<versionCode>.apks`.
The `200` status goes out before the files can be verified, so the end of the
body is held back until every APK has matched Play's SHA-256. If a file fails
verification or the CDN stream breaks, the connection is aborted: the client
sees a failed transfer (for example curl exit code 18), never a complete but
unverified file.

Downloads are capped at `-max-downloads` at once for the whole server and
`-max-client-downloads` per client (an IP, an IPv6 /64, or an API key). A
client that stops reading is cut off once a single write to it has been
blocked for `-write-stall-timeout`. Slow clients that keep reading are not
affected.

| status | meaning |
|---|---|
| 200 | success |
| 400 | bad input (link, ABI, SDK, density or version code) |
| 401 | invalid API key, or a key is required and missing |
| 404 | the app is not on Google Play, or the requested `vc` is not served for this device |
| 422 | paid or otherwise unavailable app |
| 429 | client rate limit exceeded, or this client already has `-max-client-downloads` downloads running (`Retry-After` set) |
| 502 | Google Play or its CDN returned an error |
| 503 | Google Play is rate limiting the server's sessions, or the server already has `-max-downloads` downloads running (`Retry-After` set) |
| 504 | Google Play did not answer within the resolve timeout |

Errors are JSON: `{"error": "..."}`. Upstream details, which may contain
session ids or signed CDN URLs, are never passed to clients. CORS is open
(`*`), `X-API-Key` is an allowed request header, and `Retry-After` and
`Content-Disposition` are exposed to browsers.

```sh
curl -s 'http://127.0.0.1:8080/api/info?url=com.example.app'
curl -fOJ 'http://127.0.0.1:8080/api/download?url=com.example.app&abi=arm64-v8a'
```

`-f` (`--fail`) makes curl exit with an error on a 4xx or 5xx answer instead
of saving the JSON error body as a file named `download`. To read the error,
leave out `-OJ`, or run the same query against `/api/info`.

### Rate limits and API keys

Requests to `/api/*` are limited with a token bucket. `/healthz` and
`/openapi.json` are not limited.

| caller | identified by | default | flags |
|---|---|---|---|
| anonymous | client IP (IPv6: its /64) | 30/min, burst 10 | `-rate`, `-burst` |
| valid API key | the key | 300/min, burst 60 | `-key-rate`, `-key-burst` |

A rate of `-1` disables that limit. The client IP is the TCP peer. IPv6
clients share one quota per /64, because a single user or host normally holds
a whole /64 and could otherwise rotate addresses to escape the limit.
`X-Forwarded-For` is honoured only when the peer matches `-trusted-proxies`,
and then the rightmost untrusted hop is used, so clients cannot spoof it.
Idle buckets are evicted and at most `-max-clients` are kept.

API keys are optional. Put them in a file, one per line (`#` comments
allowed), and pass `-keys-file`. Keep that file out of version control.
Clients send `X-API-Key: <key>` (preferred) or `?key=<key>`. An unknown key
gets 401 and still uses up the caller's anonymous quota. With `-require-key`,
requests without a key also get 401. Keys are compared in constant time and
are never logged.

### Configuration

Every flag can also be set with an `APKD_*` environment variable. Flags take
precedence over the environment.

| flag | env | default | meaning |
|---|---|---|---|
| `-addr` | `APKD_ADDR` | `127.0.0.1:8080` | listen address |
| `-rate` / `-burst` | `APKD_RATE` / `APKD_BURST` | 30 / 10 | anonymous quota per IP or IPv6 /64 (per minute) |
| `-key-rate` / `-key-burst` | `APKD_KEY_RATE` / `APKD_KEY_BURST` | 300 / 60 | quota per API key |
| `-keys-file` | `APKD_KEYS_FILE` | none | API keys file |
| `-require-key` | `APKD_REQUIRE_KEY` | false | reject `/api/*` without a valid key |
| `-trusted-proxies` | `APKD_TRUSTED_PROXIES` | none | comma-separated CIDRs/IPs allowed to set `X-Forwarded-For` |
| `-max-clients` | `APKD_MAX_CLIENTS` | 10000 | rate-limit buckets kept in memory |
| `-max-downloads` | `APKD_MAX_DOWNLOADS` | 64 | concurrent downloads, whole server (503 beyond) |
| `-max-client-downloads` | `APKD_MAX_CLIENT_DOWNLOADS` | 4 | concurrent downloads per client IP, IPv6 /64 or API key (429 beyond) |
| `-resolve-timeout` | `APKD_RESOLVE_TIMEOUT` | 30s | deadline for one Play lookup (504 after) |
| `-read-header-timeout` | `APKD_READ_HEADER_TIMEOUT` | 10s | server: read request headers |
| `-read-timeout` | `APKD_READ_TIMEOUT` | 30s | server: read the whole request |
| `-write-stall-timeout` | `APKD_WRITE_STALL_TIMEOUT` | 60s | server: abort a download whose client stops reading this long (there is no total write timeout, downloads stream) |
| `-idle-timeout` | `APKD_IDLE_TIMEOUT` | 120s | server: keep-alive idle time |
| `-shutdown-timeout` | `APKD_SHUTDOWN_TIMEOUT` | 30s | graceful drain on SIGINT/SIGTERM |
| `-dial-timeout` | `APKD_DIAL_TIMEOUT` | 10s | upstream TCP connect |
| `-tls-timeout` | `APKD_TLS_TIMEOUT` | 10s | upstream TLS handshake |
| `-response-header-timeout` | `APKD_RESPONSE_HEADER_TIMEOUT` | 30s | upstream response headers |
| `-google-timeout` | `APKD_GOOGLE_TIMEOUT` | 60s | total time per Google Play API request |
| `-cdn-idle-timeout` | `APKD_CDN_IDLE_TIMEOUT` | 60s | abort a CDN download stalled this long (no total cap) |
| `-sessions` | `APKD_SESSIONS` | 2 | anonymous device sessions per device profile |
| `-session-ttl` | `APKD_SESSION_TTL` | 8h | session lifetime |
| `-locale` | `APKD_LOCALE` | en-US | locale presented to Google Play |

Each request is logged as one structured line with method, path, package,
status, bytes, duration and client IP, plus `aborted` (`checksum mismatch`,
`client stalled` or `stream failed`) when a download was cut off. Query strings, headers, cookies, keys,
tokens and device ids are never logged.

If you expose the API beyond localhost, put it behind a TLS-terminating
reverse proxy, set `-trusted-proxies` to that proxy, and consider
`-require-key`.

## How it works

APKd talks to Google Play the way an Android device does, over Play's
anonymous lane on `play.googleapis.com`. No Google account is involved, and
only free apps are served.

1. **Check-in.** APKd registers a virtual device built from a real device
   profile (`POST /checkin`) and receives a device id and consistency token.
2. **Device config upload.** It uploads the device's configuration
   (`POST /fdfe/uploadDeviceConfig`): ABIs, SDK level, screen density,
   features and libraries, and receives a device config token that it sends
   with every later request. Play uses this to pick the right files.
3. **Details.** It looks up the app (`POST /fdfe/getItems`) for its title,
   developer, current version code and offer.
4. **Delivery.** It asks for the delivery data
   (`GET /fdfe/delivery`), which lists the base APK, the config splits, any
   OBB files, and the SHA-256 of each APK (OBBs come with SHA-1 only). Paid, removed or incompatible apps are
   refused here.
5. **CDN fetch.** It streams every file from Play's CDN.
6. **Verification.** It hashes each file while streaming and compares it with
   the SHA-256 from the delivery data. Any mismatch fails the download. The
   manifest records the SHA-256 of every file written, OBBs included.

```
 client                APKd                                     Google Play (play.googleapis.com)
   │ GET /api/download?url=<play link>
   │──────────▶ parse link → package
   │            session pool: live session for this device profile?
   │              └ if not:            ─────▶ POST /checkin                  → device id + consistency token
   │                                   ─────▶ POST /fdfe/uploadDeviceConfig  → device config token
   │            details                ─────▶ POST /fdfe/getItems            → title, versionCode, offer
   │            delivery               ─────▶ GET  /fdfe/delivery            → base + splits + OBB + sha256
   │            stream each file       ─────▶ Play CDN (verified against sha256)
   │◀────────── .apk, or .apks zip of base + splits (+ OBB)
```

### Requests

Every anonymous request carries a Dalvik-style `User-Agent`,
`accept-language`, `x-dfe-userlanguages` and `x-ps-rh`. The `x-ps-rh` header
is a gzipped, base64-encoded `RequestHeader` protobuf with timestamps,
locale, device metadata and a fresh UUID. It is regenerated for every
request.

The anonymous details and delivery requests (`getItems`, `delivery`) also
carry `x-dfe-device-config-token`, the token returned by
`uploadDeviceConfig`. Without it Play ignores the uploaded device
configuration and serves the stock splits for the device model. With it,
the `abi`, `dpi` and `sdk` options take effect.

### Sessions

`internal/auth` keeps a pool of anonymous device sessions for each device
profile. A session is created by check-in plus device config upload, cached
for about 8 hours, then rotated. Sessions are created lazily, up to
`-sessions` per profile, and concurrent cold requests share one
registration. A session that gets 401 is dropped. One that gets 429 is backed
off exponentially (30 s, doubling, capped at 15 min). When every session is
backed off, the API answers 503 with `Retry-After`.

The `abi`, `sdk` and `dpi` options shape the device configuration that is
uploaded, so Play itself chooses the matching config splits. APKd always
presents the same phone and changes only those properties.

### Source layout

```
api/                 OpenAPI 3 spec (embedded in the binary)
cmd/apkd/            entry point: flags and environment, CLI, server wiring
internal/playurl/    Play link or package name → package
internal/device/     device profiles (ABI, SDK, density, locale)
internal/auth/       session pool: lazy creation, rotation, backoff
internal/gplay/      check-in, device config, details and delivery
internal/playpb/     protobuf messages for the Play protocol
internal/download/   streaming, verification and .apks packaging
internal/apksig/     signing certificates from the APK Signing Block (v2, v3, v3.1)
internal/apk/        domain types and the Resolver interface
internal/server/     HTTP API, rate limits, keys, timeouts, logging
internal/options/    shared validation of abi, sdk, dpi and vc
testdata/fixtures/   recorded Play responses for hermetic tests
```

## Limitations

- **Free apps only.** Paid apps, and apps that need a purchase or a Google
  account, cannot be downloaded.
- **Undocumented endpoint.** APKd uses Google Play's internal, undocumented
  device API. Google may change it, restrict it or turn it off at any time,
  and APKd may stop working without notice.
- **Availability.** Some apps are region-restricted, device-restricted or
  removed. Play decides what it serves to each device profile.
- **Older versions.** Only recent older version codes are served; very old
  ones are reported as not found.
- **Rate limits.** Google Play rate limits anonymous sessions. Heavy use
  will see 503 responses with `Retry-After`.

## Responsible use

APKd is for **authorised security research only**, such as testing your own
apps, apps in a bug bounty or penetration test scope, or apps whose owner has
given you permission.

- Do not repackage, modify for redistribution, mirror or redistribute
  downloaded apps.
- Respect app developers' rights and the
  [Google Play Terms of Service](https://play.google.com/about/play-terms/).
- Report any vulnerabilities you find to the app's developer through their
  disclosure process.
- Do not use APKd to get around paywalls, licensing or other access controls.

## Disclaimer

APKd is provided "as is", without warranty of any kind; see sections 15 and
16 of the [licence](LICENSE). You are solely responsible for how you use it,
and for complying with all laws, contracts and terms of service that apply
to you, including Google's.

APKd is not affiliated with, endorsed by or sponsored by Google LLC.
"Google Play" and "Android" are trademarks of Google LLC.

## Licence and credits

APKd is free software, licensed under the
[GNU General Public License v3.0 or later](LICENSE)
(SPDX: `GPL-3.0-or-later`).

APKd is an independent Go implementation. It includes material from
[gplayapi](https://github.com/AuroraOSS/gplayapi) by Aurora OSS, also licensed
GPL-3.0-or-later:

- the device profile in `internal/device/profiles/`;
- the request header constants in `internal/gplay/registrar.go` and
  `internal/gplay/signer.go`;
- the protobuf message and field naming in `internal/playpb/`.

Many thanks to the gplayapi authors and contributors.

## Development

Contributions are welcome. Please read [CONTRIBUTING.md](CONTRIBUTING.md)
first. The project follows strict test-driven development and its tests are
hermetic.

```sh
make help           # list targets
make lint           # gofmt check + go vet
make test-race      # hermetic tests with the race detector
make build          # bin/apkd, with the version from git
```

Releases are made by pushing a version tag: `git tag v0.2.0 && git push
origin v0.2.0`. The [release workflow](.github/workflows/release.yml) then
runs the tests, builds the archives with GoReleaser, publishes them with
`checksums.txt` to GitHub Releases and attests their build provenance.
`make release-snapshot` builds the same archives locally without publishing.

To report a security vulnerability, see [SECURITY.md](SECURITY.md). Please
do not open a public issue.

Everyone taking part is expected to follow the
[Code of Conduct](CODE_OF_CONDUCT.md).
