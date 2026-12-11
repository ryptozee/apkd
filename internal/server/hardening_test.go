// SPDX-License-Identifier: GPL-3.0-or-later

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ryptozee/apkd/internal/apk"
	"github.com/ryptozee/apkd/internal/auth"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock { return &fakeClock{t: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)} }
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *fakeClock) Advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type resolverFunc func(ctx context.Context, pkg string, opt apk.Options) (*apk.Release, error)

func (f resolverFunc) Resolve(ctx context.Context, pkg string, opt apk.Options) (*apk.Release, error) {
	return f(ctx, pkg, opt)
}

func okResolver() *fakeResolver {
	return &fakeResolver{rel: release(apk.File{Name: "base.apk", Type: apk.Base})}
}

// do sends a GET from remote with optional headers.
func do(t *testing.T, h http.Handler, target, remote string, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if remote != "" {
		req.RemoteAddr = remote
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func wantJSONError(t *testing.T, rec *httptest.ResponseRecorder, status int) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d (body %s)", rec.Code, status, rec.Body)
	}
	var e struct{ Error string }
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e.Error == "" {
		t.Fatalf("want JSON {error}, got %s", rec.Body)
	}
}

// ---------- /healthz ----------

func TestHealthzOKAndNotRateLimited(t *testing.T) {
	h := New(okResolver(), http.DefaultClient, Config{
		Anonymous: Limit{PerMinute: 1, Burst: 1}, RequireKey: true, Keys: []string{"k"}, Now: newClock().Now,
	})
	for i := 0; i < 5; i++ {
		rec := do(t, h, "/healthz", "")
		if rec.Code != 200 {
			t.Fatalf("healthz #%d status = %d", i, rec.Code)
		}
		var got map[string]string
		if json.Unmarshal(rec.Body.Bytes(), &got); got["status"] != "ok" {
			t.Fatalf("body = %s", rec.Body)
		}
	}
}

// ---------- rate limiting ----------

func TestRateLimitAnonymous429WithRetryAfter(t *testing.T) {
	c := newClock()
	h := New(okResolver(), http.DefaultClient, Config{Anonymous: Limit{PerMinute: 60, Burst: 2}, Now: c.Now})
	for i := 0; i < 2; i++ {
		if rec := do(t, h, "/api/info?url=com.a.b", "198.51.100.7:1000"); rec.Code != 200 {
			t.Fatalf("request %d: status %d", i, rec.Code)
		}
	}
	rec := do(t, h, "/api/info?url=com.a.b", "198.51.100.7:2000") // same IP, other port
	wantJSONError(t, rec, http.StatusTooManyRequests)
	if ra := rec.Header().Get("Retry-After"); ra != "1" {
		t.Fatalf("Retry-After = %q, want 1", ra)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatal("429 must carry CORS headers so browsers can read it")
	}
	c.Advance(time.Second)
	if rec := do(t, h, "/api/info?url=com.a.b", "198.51.100.7:1000"); rec.Code != 200 {
		t.Fatalf("after refill: status %d", rec.Code)
	}
}

func TestRateLimitIsPerIP(t *testing.T) {
	h := New(okResolver(), http.DefaultClient, Config{Anonymous: Limit{PerMinute: 1, Burst: 1}, Now: newClock().Now})
	if do(t, h, "/api/info?url=com.a.b", "198.51.100.1:1").Code != 200 {
		t.Fatal("first IP")
	}
	if do(t, h, "/api/info?url=com.a.b", "198.51.100.2:1").Code != 200 {
		t.Fatal("second IP must have its own bucket")
	}
	if do(t, h, "/api/info?url=com.a.b", "198.51.100.1:1").Code != 429 {
		t.Fatal("first IP should now be limited")
	}
}

// An IPv6 user normally holds a whole /64, so a per-address quota could be
// sidestepped by rotating addresses within it.
func TestRateLimitGroupsIPv6By64(t *testing.T) {
	h := New(okResolver(), http.DefaultClient, Config{Anonymous: Limit{PerMinute: 1, Burst: 1}, Now: newClock().Now})
	if do(t, h, "/api/info?url=com.a.b", "[2001:db8:1:2::1]:1").Code != 200 {
		t.Fatal("first address")
	}
	if code := do(t, h, "/api/info?url=com.a.b", "[2001:db8:1:2:ffff::9]:1").Code; code != 429 {
		t.Fatalf("another address in the same /64: status %d, want 429", code)
	}
	if do(t, h, "/api/info?url=com.a.b", "[2001:db8:1:3::1]:1").Code != 200 {
		t.Fatal("a different /64 must have its own bucket")
	}
	if do(t, h, "/api/info?url=com.a.b", "[::ffff:198.51.100.9]:1").Code != 200 {
		t.Fatal("an IPv4-mapped address is still limited per IPv4 address")
	}
}

func TestRateLimitKey(t *testing.T) {
	for in, want := range map[string]string{
		"198.51.100.7":         "198.51.100.7",
		"2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64",
		"::1":                  "::/64",
		"not-an-ip":            "not-an-ip",
	} {
		if got := rateKey(in); got != want {
			t.Errorf("rateKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestXForwardedForIgnoredFromUntrustedPeer(t *testing.T) {
	h := New(okResolver(), http.DefaultClient, Config{Anonymous: Limit{PerMinute: 1, Burst: 1}, Now: newClock().Now})
	do(t, h, "/api/info?url=com.a.b", "198.51.100.1:1", "X-Forwarded-For", "1.1.1.1")
	rec := do(t, h, "/api/info?url=com.a.b", "198.51.100.1:1", "X-Forwarded-For", "2.2.2.2")
	if rec.Code != 429 {
		t.Fatalf("spoofed XFF from untrusted peer bypassed limit: %d", rec.Code)
	}
}

func TestXForwardedForTrustedProxy(t *testing.T) {
	h := New(okResolver(), http.DefaultClient, Config{
		Anonymous:      Limit{PerMinute: 1, Burst: 1},
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		Now:            newClock().Now,
	})
	proxy := "10.0.0.1:5555"
	if do(t, h, "/api/info?url=com.a.b", proxy, "X-Forwarded-For", "203.0.113.5, 10.0.0.2").Code != 200 {
		t.Fatal("client A first request")
	}
	if do(t, h, "/api/info?url=com.a.b", proxy, "X-Forwarded-For", "203.0.113.6").Code != 200 {
		t.Fatal("client B behind the same proxy must have its own bucket")
	}
	// A client-supplied leftmost entry must not let A escape: rightmost untrusted wins.
	if do(t, h, "/api/info?url=com.a.b", proxy, "X-Forwarded-For", "6.6.6.6, 203.0.113.5").Code != 429 {
		t.Fatal("client A spoofed a leftmost XFF entry and escaped its bucket")
	}
}

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	cases := []struct{ remote, xff, want string }{
		{"198.51.100.1:80", "", "198.51.100.1"},
		{"198.51.100.1:80", "1.2.3.4", "198.51.100.1"},
		{"10.0.0.1:80", "", "10.0.0.1"},
		{"10.0.0.1:80", "1.2.3.4", "1.2.3.4"},
		{"10.0.0.1:80", "1.2.3.4, 5.6.7.8, 10.9.9.9", "5.6.7.8"},
		{"10.0.0.1:80", "10.1.1.1, 10.2.2.2", "10.1.1.1"},
		{"10.0.0.1:80", "garbage", "10.0.0.1"},
		{"[::1]:80", "2001:db8::1", "2001:db8::1"},
		{"not-an-addr", "", "not-an-addr"},
	}
	for _, tc := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = tc.remote
		if tc.xff != "" {
			r.Header.Set("X-Forwarded-For", tc.xff)
		}
		if got := clientIP(r, trusted); got != tc.want {
			t.Errorf("clientIP(%q, %q) = %q, want %q", tc.remote, tc.xff, got, tc.want)
		}
	}
}

func TestLimiterEvictsIdleAndCapsMemory(t *testing.T) {
	c := newClock()
	l := newLimiter(Limit{PerMinute: 60, Burst: 2}, 3, c.Now)
	for _, ip := range []string{"a", "b", "c"} {
		l.allow(ip)
	}
	if l.size() != 3 {
		t.Fatalf("size = %d", l.size())
	}
	// Idle buckets (fully refilled) are evicted first when the cap is hit.
	c.Advance(time.Minute)
	l.allow("c")
	l.allow("d")
	if l.size() > 3 {
		t.Fatalf("size = %d exceeds cap", l.size())
	}
	if _, ok := l.buckets["c"]; !ok {
		t.Fatal("active bucket c was evicted while idle ones existed")
	}
	// No idle buckets: still never exceeds the cap (evicts least recently seen).
	for i := 0; i < 50; i++ {
		l.allow(fmt.Sprint("x", i))
		if l.size() > 3 {
			t.Fatalf("size = %d exceeds cap", l.size())
		}
	}
}

func TestLimiterDisabled(t *testing.T) {
	l := newLimiter(Limit{PerMinute: -1}, 10, newClock().Now)
	for i := 0; i < 1000; i++ {
		if ok, _ := l.allow("a"); !ok {
			t.Fatal("disabled limiter limited")
		}
	}
	if l.size() != 0 {
		t.Fatal("disabled limiter must not keep state")
	}
}

// ---------- API keys ----------

func TestAPIKeys(t *testing.T) {
	newH := func(require bool) http.Handler {
		return New(okResolver(), http.DefaultClient, Config{
			Anonymous:  Limit{PerMinute: 1, Burst: 1},
			Keyed:      Limit{PerMinute: 1, Burst: 3},
			Keys:       []string{"good-key-1", "good-key-2"},
			RequireKey: require,
			Now:        newClock().Now,
		})
	}
	ip := "198.51.100.9:1"

	t.Run("valid header key gets higher quota", func(t *testing.T) {
		h := newH(false)
		for i := 0; i < 3; i++ {
			if rec := do(t, h, "/api/info?url=com.a.b", ip, "X-API-Key", "good-key-1"); rec.Code != 200 {
				t.Fatalf("keyed request %d: %d", i, rec.Code)
			}
		}
		if rec := do(t, h, "/api/info?url=com.a.b", ip, "X-API-Key", "good-key-1"); rec.Code != 429 {
			t.Fatalf("keyed quota exhausted: %d", rec.Code)
		}
		// The key's quota is separate from the IP's anonymous quota.
		if rec := do(t, h, "/api/info?url=com.a.b", ip); rec.Code != 200 {
			t.Fatalf("anonymous after keyed: %d", rec.Code)
		}
	})
	t.Run("query key works", func(t *testing.T) {
		h := newH(false)
		for i := 0; i < 3; i++ {
			if rec := do(t, h, "/api/info?url=com.a.b&key=good-key-2", ip); rec.Code != 200 {
				t.Fatalf("query-keyed request %d: %d", i, rec.Code)
			}
		}
	})
	t.Run("invalid key is 401", func(t *testing.T) {
		h := newH(false)
		wantJSONError(t, do(t, h, "/api/info?url=com.a.b", ip, "X-API-Key", "nope"), 401)
		wantJSONError(t, do(t, newH(false), "/api/info?url=com.a.b&key=nope", ip), 401)
	})
	t.Run("invalid keys still cost the IP bucket", func(t *testing.T) {
		h := newH(false)
		wantJSONError(t, do(t, h, "/api/info?url=com.a.b", ip, "X-API-Key", "guess1"), 401)
		wantJSONError(t, do(t, h, "/api/info?url=com.a.b", ip, "X-API-Key", "guess2"), 429)
	})
	t.Run("no key uses anonymous quota", func(t *testing.T) {
		h := newH(false)
		if do(t, h, "/api/info?url=com.a.b", ip).Code != 200 {
			t.Fatal("anonymous first")
		}
		if do(t, h, "/api/info?url=com.a.b", ip).Code != 429 {
			t.Fatal("anonymous second should be limited")
		}
	})
	t.Run("required", func(t *testing.T) {
		h := newH(true)
		wantJSONError(t, do(t, h, "/api/info?url=com.a.b", ip), 401)
		if rec := do(t, h, "/api/info?url=com.a.b", ip, "X-API-Key", "good-key-1"); rec.Code != 200 {
			t.Fatalf("required + valid: %d", rec.Code)
		}
	})
}

func TestKeyStore(t *testing.T) {
	ks := newKeyStore([]string{"alpha", "beta", ""})
	if i, ok := ks.lookup("beta"); !ok || i != 1 {
		t.Fatalf("lookup beta = %d,%v", i, ok)
	}
	for _, bad := range []string{"", "alph", "alphaa", "BETA"} {
		if _, ok := ks.lookup(bad); ok {
			t.Fatalf("lookup %q succeeded", bad)
		}
	}
	if newKeyStore(nil).enabled() {
		t.Fatal("empty store must be disabled")
	}
}

// ---------- CORS preflight ----------

func TestCORSPreflight(t *testing.T) {
	h := New(okResolver(), http.DefaultClient, Config{Anonymous: Limit{PerMinute: 1, Burst: 1}, RequireKey: true, Keys: []string{"k"}})
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodOptions, "/api/download?url=com.a.b", nil)
		req.Header.Set("Origin", "https://example.org")
		req.Header.Set("Access-Control-Request-Method", "GET")
		req.Header.Set("Access-Control-Request-Headers", "x-api-key")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("preflight status = %d", rec.Code)
		}
		if !strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "X-API-Key") {
			t.Fatalf("allow-headers = %q", rec.Header().Get("Access-Control-Allow-Headers"))
		}
	}
	rec := do(t, h, "/api/info?url=com.a.b", "", "X-API-Key", "k")
	exp := rec.Header().Get("Access-Control-Expose-Headers")
	if !strings.Contains(exp, "Retry-After") || !strings.Contains(exp, "Content-Disposition") {
		t.Fatalf("expose-headers = %q", exp)
	}
}

// ---------- resolver error mapping and deadlines ----------

func TestResolverRateLimitedIs503WithRetryAfter(t *testing.T) {
	c := newClock()
	retry := &auth.RetryError{RetryAt: c.Now().Add(90*time.Second + time.Millisecond)}
	cases := []struct {
		name string
		err  error
		ra   string
	}{
		{"pool retry error", fmt.Errorf("gplay: %w", retry), "91"},
		{"bare 429", fmt.Errorf("delivery: %w", auth.ErrRateLimited), "30"},
		{"retry time in the past", &auth.RetryError{RetryAt: c.Now().Add(-time.Hour)}, "1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := New(&fakeResolver{err: tc.err}, http.DefaultClient, Config{Now: c.Now})
			rec := do(t, h, "/api/info?url=com.a.b", "")
			wantJSONError(t, rec, http.StatusServiceUnavailable)
			if got := rec.Header().Get("Retry-After"); got != tc.ra {
				t.Fatalf("Retry-After = %q, want %q", got, tc.ra)
			}
		})
	}
}

func TestResolverDeadlineIs504(t *testing.T) {
	var deadline time.Time
	r := resolverFunc(func(ctx context.Context, _ string, _ apk.Options) (*apk.Release, error) {
		deadline, _ = ctx.Deadline()
		<-ctx.Done()
		return nil, fmt.Errorf("details: %w", ctx.Err())
	})
	start := time.Now()
	h := New(r, http.DefaultClient, Config{ResolveTimeout: 20 * time.Millisecond})
	wantJSONError(t, do(t, h, "/api/info?url=com.a.b", ""), http.StatusGatewayTimeout)
	if deadline.IsZero() || deadline.Sub(start) > time.Second {
		t.Fatalf("resolver ctx deadline = %v", deadline)
	}
}

func TestDefaultResolveTimeoutIs30s(t *testing.T) {
	var deadline time.Time
	r := resolverFunc(func(ctx context.Context, _ string, _ apk.Options) (*apk.Release, error) {
		deadline, _ = ctx.Deadline()
		return nil, apk.ErrNotFound
	})
	start := time.Now()
	do(t, New(r, http.DefaultClient, Config{}), "/api/info?url=com.a.b", "")
	if d := deadline.Sub(start); d < 29*time.Second || d > 31*time.Second {
		t.Fatalf("default resolve deadline = %v from now", d)
	}
}

func TestDownloadStreamNotBoundByResolveDeadline(t *testing.T) {
	c := cdn(t, map[string]string{"/b": "BODY"}, nil)
	r := resolverFunc(func(ctx context.Context, _ string, _ apk.Options) (*apk.Release, error) {
		return release(apk.File{Name: "base.apk", Type: apk.Base, URL: c.URL + "/b"}), nil
	})
	h := New(r, c.Client(), Config{ResolveTimeout: time.Nanosecond})
	rec := do(t, h, "/api/download?url=com.a.b", "")
	if rec.Code != 200 || rec.Body.String() != "BODY" {
		t.Fatalf("status %d body %q: CDN fetch must use the request ctx, not the resolve deadline", rec.Code, rec.Body)
	}
}

// ---------- logging ----------

func TestRequestLogFieldsAndNoSecrets(t *testing.T) {
	secrets := []string{"sekrit-api-key", "DownloadAuth=cookieval", "gsf-1234abcd", "ya29.tokenvalue", "key="}
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	c := newClock()
	r := resolverFunc(func(ctx context.Context, _ string, _ apk.Options) (*apk.Release, error) {
		c.Advance(1500 * time.Millisecond)
		return nil, errors.New("play rejected androidId gsf-1234abcd with token ya29.tokenvalue")
	})
	h := New(r, http.DefaultClient, Config{Keys: []string{"sekrit-api-key"}, Logger: logger, Now: c.Now})

	rec := do(t, h, "/api/info?url=com.a.b&key=sekrit-api-key&abi=x86", "198.51.100.3:44",
		"X-API-Key", "sekrit-api-key", "Cookie", "DownloadAuth=cookieval", "Authorization", "Bearer ya29.tokenvalue")
	if strings.Contains(rec.Body.String(), "gsf-1234abcd") || strings.Contains(rec.Body.String(), "ya29") {
		t.Fatalf("upstream error details leaked to public client: %s", rec.Body)
	}
	do(t, h, "/api/info?url=com.a.b&key=wrong-sekrit-api-key", "198.51.100.3:44")

	out := buf.String()
	for _, s := range secrets {
		if strings.Contains(out, s) {
			t.Fatalf("log leaks %q:\n%s", s, out)
		}
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(strings.SplitN(out, "\n", 2)[0]), &line); err != nil {
		t.Fatalf("log line not JSON: %v\n%s", err, out)
	}
	want := map[string]any{
		"method": "GET", "path": "/api/info", "package": "com.a.b",
		"status": float64(502), "ip": "198.51.100.3",
	}
	for k, v := range want {
		if line[k] != v {
			t.Fatalf("log[%q] = %v, want %v (line %v)", k, line[k], v, line)
		}
	}
	if b, ok := line["bytes"].(float64); !ok || b <= 0 {
		t.Fatalf("bytes = %v", line["bytes"])
	}
	if d, ok := line["duration"].(float64); !ok || time.Duration(d) != 1500*time.Millisecond {
		t.Fatalf("duration = %v", line["duration"])
	}
}

// ---------- OpenAPI ----------

func TestOpenAPISpecServedAndListsEveryRoute(t *testing.T) {
	h := New(okResolver(), http.DefaultClient, Config{Anonymous: Limit{PerMinute: 1, Burst: 1}, RequireKey: true, Keys: []string{"k"}})
	rec := do(t, h, "/openapi.json", "")
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content-type = %q", ct)
	}
	var spec struct {
		OpenAPI string                    `json:"openapi"`
		Paths   map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &spec); err != nil {
		t.Fatalf("spec does not parse: %v", err)
	}
	if !strings.HasPrefix(spec.OpenAPI, "3.") {
		t.Fatalf("openapi = %q", spec.OpenAPI)
	}
	if len(routes) == 0 {
		t.Fatal("no routes registered")
	}
	for _, rt := range routes {
		method, path, _ := strings.Cut(rt.pattern, " ")
		ops, ok := spec.Paths[path]
		if !ok {
			t.Fatalf("spec is missing path %s", path)
		}
		if _, ok := ops[strings.ToLower(method)]; !ok {
			t.Fatalf("spec is missing %s %s", method, path)
		}
	}
	if len(spec.Paths) != len(routes) {
		t.Fatalf("spec lists %d paths, server has %d routes", len(spec.Paths), len(routes))
	}
	// Second request: not rate-limited.
	if do(t, h, "/openapi.json", "").Code != 200 {
		t.Fatal("openapi.json must not be rate-limited")
	}
}

var _ = io.Discard
