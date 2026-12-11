// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ryptozee/apkd/internal/apk"
	"github.com/ryptozee/apkd/internal/options"
	"github.com/ryptozee/apkd/internal/server"
)

// config is everything apkd reads from flags and APKD_* environment variables.
// Flags win over the environment, which wins over defaults.
type config struct {
	addr string

	// CLI mode: download one app into dir instead of serving.
	download, dir string
	opt           apk.Options // -abi, -sdk, -dpi, -vc
	verbose       bool        // -v

	showVersion bool // -version

	anon, keyed server.Limit
	keysFile    string
	requireKey  bool
	trusted     []netip.Prefix
	maxClients  int

	maxDownloads, maxClientDownloads int
	writeStall                       time.Duration

	resolveTimeout  time.Duration
	server          server.ServerTimeouts
	google, cdn     server.ClientTimeouts
	shutdownTimeout time.Duration

	sessions   int
	sessionTTL time.Duration
	locale     string
}

// envFlags registers flags whose defaults come from APKD_* variables, and
// remembers the first malformed variable.
type envFlags struct {
	fs     *flag.FlagSet
	getenv func(string) string
	err    error
}

func (e *envFlags) env(name string) (string, bool) {
	v := strings.TrimSpace(e.getenv(name))
	return v, v != ""
}

func (e *envFlags) fail(name, v string, err error) {
	if e.err == nil {
		e.err = fmt.Errorf("%s=%q: %v", name, v, err)
	}
}

func (e *envFlags) str(p *string, name, envName, def, usage string) {
	if v, ok := e.env(envName); ok {
		def = v
	}
	e.fs.StringVar(p, name, def, usage+" ($"+envName+")")
}

func (e *envFlags) boolean(p *bool, name, envName string, def bool, usage string) {
	if v, ok := e.env(envName); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			e.fail(envName, v, err)
		}
		def = b
	}
	e.fs.BoolVar(p, name, def, usage+" ($"+envName+")")
}

func (e *envFlags) integer(p *int, name, envName string, def int, usage string) {
	if v, ok := e.env(envName); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			e.fail(envName, v, err)
		}
		def = n
	}
	e.fs.IntVar(p, name, def, usage+" ($"+envName+")")
}

func (e *envFlags) float(p *float64, name, envName string, def float64, usage string) {
	if v, ok := e.env(envName); ok {
		n, err := strconv.ParseFloat(v, 64)
		if err != nil {
			e.fail(envName, v, err)
		}
		def = n
	}
	e.fs.Float64Var(p, name, def, usage+" ($"+envName+")")
}

func (e *envFlags) duration(p *time.Duration, name, envName string, def time.Duration, usage string) {
	if v, ok := e.env(envName); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			e.fail(envName, v, err)
		}
		def = d
	}
	e.fs.DurationVar(p, name, def, usage+" ($"+envName+")")
}

// parseConfig reads flags (args, without the program name) and environment.
func parseConfig(args []string, getenv func(string) string) (config, error) {
	var c config
	fs := flag.NewFlagSet("apkd", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	e := &envFlags{fs: fs, getenv: getenv}

	fs.StringVar(&c.download, "download", "", "download one app (Google Play `link` or package name), verify every file's SHA-256,\nwrite a <file>.json provenance manifest beside it, and exit")
	fs.StringVar(&c.dir, "dir", ".", "with -download: `directory` to save into (created if missing)")
	fs.BoolVar(&c.verbose, "v", false, "with -download: log each Google Play step and CDN fetch to stderr\n(status, timing, bytes; never tokens, cookies or URLs)")
	var abi, sdk, dpi, vc string
	fs.StringVar(&abi, "abi", "", "native `abi`: "+strings.Join(options.ABIs, ", ")+"\n(default: the device profile's, arm64-v8a)")
	fs.StringVar(&sdk, "sdk", "", fmt.Sprintf("Android API `level`, %d-%d (default: the device profile's)", options.MinSDK, options.MaxSDK))
	fs.StringVar(&dpi, "dpi", "", "screen `density`: "+strings.Join(options.Densities, ", ")+"\n(default: the device profile's)")
	fs.StringVar(&vc, "vc", "", "version `code` to download (default: the latest)")
	fs.BoolVar(&c.showVersion, "version", false, "print the version and exit")
	e.str(&c.addr, "addr", "APKD_ADDR", "127.0.0.1:8080", "listen address")

	e.float(&c.anon.PerMinute, "rate", "APKD_RATE", server.DefaultAnonymous.PerMinute, "anonymous requests per minute per client IP, IPv6 per /64 (-1 disables)")
	e.integer(&c.anon.Burst, "burst", "APKD_BURST", server.DefaultAnonymous.Burst, "anonymous burst per client IP, IPv6 per /64")
	e.float(&c.keyed.PerMinute, "key-rate", "APKD_KEY_RATE", server.DefaultKeyed.PerMinute, "requests per minute per API key (-1 disables)")
	e.integer(&c.keyed.Burst, "key-burst", "APKD_KEY_BURST", server.DefaultKeyed.Burst, "burst per API key")
	e.str(&c.keysFile, "keys-file", "APKD_KEYS_FILE", "", "file of API keys, one per line (# comments)")
	e.boolean(&c.requireKey, "require-key", "APKD_REQUIRE_KEY", false, "reject /api/* requests without a valid API key")
	var trusted string
	e.str(&trusted, "trusted-proxies", "APKD_TRUSTED_PROXIES", "", "comma-separated CIDRs/IPs allowed to set X-Forwarded-For")
	e.integer(&c.maxClients, "max-clients", "APKD_MAX_CLIENTS", 10000, "max rate-limit buckets kept in memory")
	e.integer(&c.maxDownloads, "max-downloads", "APKD_MAX_DOWNLOADS", server.DefaultMaxDownloads, "concurrent downloads, whole server (503 beyond)")
	e.integer(&c.maxClientDownloads, "max-client-downloads", "APKD_MAX_CLIENT_DOWNLOADS", server.DefaultMaxClientDownloads, "concurrent downloads per client IP or API key (429 beyond)")
	e.duration(&c.writeStall, "write-stall-timeout", "APKD_WRITE_STALL_TIMEOUT", server.DefaultWriteStall, "server: abort a download whose client stops reading this long")

	e.duration(&c.resolveTimeout, "resolve-timeout", "APKD_RESOLVE_TIMEOUT", 30*time.Second, "deadline for one Google Play lookup")
	e.duration(&c.server.ReadHeader, "read-header-timeout", "APKD_READ_HEADER_TIMEOUT", 10*time.Second, "server: time to read request headers")
	e.duration(&c.server.Read, "read-timeout", "APKD_READ_TIMEOUT", 30*time.Second, "server: time to read the whole request")
	e.duration(&c.server.Idle, "idle-timeout", "APKD_IDLE_TIMEOUT", 120*time.Second, "server: keep-alive idle time")
	e.duration(&c.shutdownTimeout, "shutdown-timeout", "APKD_SHUTDOWN_TIMEOUT", 30*time.Second, "grace period for in-flight requests on SIGINT/SIGTERM")

	var dial, tlsHS, respHdr time.Duration
	e.duration(&dial, "dial-timeout", "APKD_DIAL_TIMEOUT", 10*time.Second, "upstream: TCP connect timeout")
	e.duration(&tlsHS, "tls-timeout", "APKD_TLS_TIMEOUT", 10*time.Second, "upstream: TLS handshake timeout")
	e.duration(&respHdr, "response-header-timeout", "APKD_RESPONSE_HEADER_TIMEOUT", 30*time.Second, "upstream: wait for response headers")
	e.duration(&c.google.Total, "google-timeout", "APKD_GOOGLE_TIMEOUT", 60*time.Second, "Google Play API: total time per request")
	e.duration(&c.cdn.IdleRead, "cdn-idle-timeout", "APKD_CDN_IDLE_TIMEOUT", 60*time.Second, "Play CDN: abort a download stalled this long (no total cap)")

	e.integer(&c.sessions, "sessions", "APKD_SESSIONS", 2, "anonymous device sessions per device profile")
	e.duration(&c.sessionTTL, "session-ttl", "APKD_SESSION_TTL", 8*time.Hour, "lifetime of an anonymous device session")
	e.str(&c.locale, "locale", "APKD_LOCALE", "en-US", "locale presented to Google Play")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return c, &helpError{usage: usage(fs)}
		}
		return c, err
	}
	if c.showVersion {
		return c, nil
	}
	if e.err != nil {
		return c, e.err
	}
	if c.download == "" {
		var only []string
		fs.Visit(func(f *flag.Flag) {
			if slices.Contains(downloadFlags, f.Name) || slices.Contains(deviceFlags, f.Name) {
				only = append(only, "-"+f.Name)
			}
		})
		if len(only) > 0 {
			return c, fmt.Errorf("%s only applies with -download (the HTTP API takes abi, sdk, dpi and vc per request)", strings.Join(only, ", "))
		}
	}
	if fs.NArg() > 0 {
		return c, fmt.Errorf("unexpected arguments: %q", fs.Args())
	}
	var err error
	if c.opt, err = options.Parse(abi, sdk, dpi, vc); err != nil {
		var oe *options.Error
		if errors.As(err, &oe) {
			oe.Field = "-" + oe.Field // name the flag: "-sdk: must be ..."
		}
		return c, err
	}

	c.google.Dial, c.google.TLSHandshake, c.google.ResponseHeader = dial, tlsHS, respHdr
	c.cdn.Dial, c.cdn.TLSHandshake, c.cdn.ResponseHeader = dial, tlsHS, respHdr

	if c.trusted, err = parsePrefixes(trusted); err != nil {
		return c, err
	}
	if c.requireKey && c.keysFile == "" {
		return c, errors.New("-require-key needs -keys-file")
	}
	return c, nil
}

// Flags of download mode, in help order; every other flag but -version
// configures the server.
var (
	downloadFlags = []string{"download", "dir", "v"}
	deviceFlags   = []string{"abi", "sdk", "dpi", "vc"}
	generalFlags  = []string{"version"}
)

// usage is the -h text: download mode first, then device targeting, then
// the server flags, then -version.
func usage(fs *flag.FlagSet) string {
	var b strings.Builder
	b.WriteString(`Usage:
  apkd -download <link> [-dir <path>] [-abi <abi>] [-sdk <level>] [-dpi <density>] [-vc <code>] [-v]
        download one app from Google Play into a directory, then exit
  apkd [server flags]
        run the HTTP API
  apkd -version
        print the version and exit

Download:
`)
	for _, n := range downloadFlags {
		printFlag(&b, fs.Lookup(n))
	}
	b.WriteString("\nDevice targeting (with -download; the HTTP API takes the same values per request):\n")
	for _, n := range deviceFlags {
		printFlag(&b, fs.Lookup(n))
	}
	b.WriteString("\nServer (each also read from the $APKD_* variable shown):\n")
	fs.VisitAll(func(f *flag.Flag) {
		if !slices.Contains(downloadFlags, f.Name) && !slices.Contains(deviceFlags, f.Name) && !slices.Contains(generalFlags, f.Name) {
			printFlag(&b, f)
		}
	})
	b.WriteString("\nGeneral:\n")
	for _, n := range generalFlags {
		printFlag(&b, fs.Lookup(n))
	}
	return b.String()
}

// printFlag writes one flag in the layout of flag.PrintDefaults.
func printFlag(b *strings.Builder, f *flag.Flag) {
	name, text := flag.UnquoteUsage(f)
	b.WriteString("  -" + f.Name)
	if name != "" {
		b.WriteString(" " + name)
	}
	b.WriteString("\n    \t" + strings.ReplaceAll(text, "\n", "\n    \t"))
	if d := f.DefValue; d != "" && d != "0" && d != "false" {
		if _, isString := f.Value.(flag.Getter).Get().(string); isString {
			d = strconv.Quote(d)
		}
		fmt.Fprintf(b, " (default %s)", d)
	}
	b.WriteString("\n")
}

// helpError carries -h output; it unwraps to flag.ErrHelp.
type helpError struct{ usage string }

func (h *helpError) Error() string { return h.usage }
func (h *helpError) Unwrap() error { return flag.ErrHelp }

func parsePrefixes(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if p, err := netip.ParsePrefix(f); err == nil {
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(f)
		if err != nil {
			return nil, fmt.Errorf("trusted proxy %q: not a CIDR or IP", f)
		}
		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}

// loadKeys reads API keys, one per line; blank lines and # comments are
// skipped. Errors never quote the file's contents.
func loadKeys(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("keys file: %w", err)
	}
	defer f.Close()
	var keys []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		keys = append(keys, line)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("keys file %s: read error", path)
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("keys file %s: no keys", path)
	}
	return keys, nil
}
