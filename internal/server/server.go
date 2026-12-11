// SPDX-License-Identifier: GPL-3.0-or-later

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"time"

	"github.com/ryptozee/apkd/api"
	"github.com/ryptozee/apkd/internal/apk"
	"github.com/ryptozee/apkd/internal/auth"
	"github.com/ryptozee/apkd/internal/download"
	"github.com/ryptozee/apkd/internal/options"
	"github.com/ryptozee/apkd/internal/playurl"
)

// Defaults for Config.
var (
	DefaultAnonymous = Limit{PerMinute: 30, Burst: 10}
	DefaultKeyed     = Limit{PerMinute: 300, Burst: 60}
)

const (
	defaultResolveTimeout = 30 * time.Second
	defaultMaxClients     = 10000
	// upstreamRetryAfter is sent with 503 when Play rate-limits us without
	// the pool knowing when to retry.
	upstreamRetryAfter = 30 * time.Second
)

// Config tunes the public API. The zero value is usable.
type Config struct {
	Anonymous      Limit            // per client IP (IPv6: per /64), no key; default DefaultAnonymous
	Keyed          Limit            // per valid API key; default DefaultKeyed
	Keys           []string         // valid API keys; empty disables keys
	RequireKey     bool             // reject /api/* requests without a valid key
	TrustedProxies []netip.Prefix   // peers allowed to set X-Forwarded-For
	MaxClients     int              // cap on tracked rate-limit buckets; default 10000
	ResolveTimeout time.Duration    // deadline for one Play lookup; default 30s
	Logger         *slog.Logger     // request log; default slog.Default()
	Now            func() time.Time // clock; default time.Now

	MaxDownloads       int           // concurrent downloads, whole server; default DefaultMaxDownloads
	MaxClientDownloads int           // concurrent downloads per client; default DefaultMaxClientDownloads
	WriteStall         time.Duration // longest one write to a client may block; default DefaultWriteStall
}

// withDefaults fills in every unset field.
func (c Config) withDefaults() Config {
	c.Anonymous = c.Anonymous.withDefaults(DefaultAnonymous)
	c.Keyed = c.Keyed.withDefaults(DefaultKeyed)
	if c.MaxClients <= 0 {
		c.MaxClients = defaultMaxClients
	}
	if c.ResolveTimeout <= 0 {
		c.ResolveTimeout = defaultResolveTimeout
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.MaxDownloads <= 0 {
		c.MaxDownloads = DefaultMaxDownloads
	}
	if c.MaxClientDownloads <= 0 {
		c.MaxClientDownloads = DefaultMaxClientDownloads
	}
	if c.WriteStall <= 0 {
		c.WriteStall = DefaultWriteStall
	}
	return c
}

type server struct {
	resolver apk.Resolver
	client   *http.Client
	cfg      Config
	keys     *keyStore
	anon     *limiter
	keyed    *limiter
	slots    *slots
}

type route struct {
	pattern string // "METHOD /path", as given to http.ServeMux
	limited bool   // subject to API keys and rate limits
	handler func(*server, http.ResponseWriter, *http.Request)
}

// routes is every endpoint; a test checks the OpenAPI spec lists each one.
var routes = []route{
	{"GET /api/info", true, (*server).info},
	{"GET /api/download", true, (*server).download},
	{"GET /healthz", false, (*server).healthz},
	{"GET /openapi.json", false, (*server).openapi},
}

// New returns the APKd HTTP handler. client fetches files from Play's CDN;
// build it with NewHTTPClient and an IdleRead timeout.
func New(r apk.Resolver, client *http.Client, cfg Config) http.Handler {
	cfg = cfg.withDefaults()
	s := &server{
		resolver: r,
		client:   client,
		cfg:      cfg,
		keys:     newKeyStore(cfg.Keys),
		anon:     newLimiter(cfg.Anonymous, cfg.MaxClients, cfg.Now),
		keyed:    newLimiter(cfg.Keyed, cfg.MaxClients, cfg.Now),
		slots:    newSlots(cfg.MaxDownloads, cfg.MaxClientDownloads),
	}
	mux := http.NewServeMux()
	for _, rt := range routes {
		h := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { rt.handler(s, w, r) }))
		if rt.limited {
			h = s.gate(h)
		}
		mux.Handle(rt.pattern, h)
	}
	// Log everything; CORS sits outside the gate so browsers can read 401/429.
	return s.logRequests(cors(mux))
}

func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Expose-Headers", "Retry-After, Content-Disposition, Content-Length")
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			h.Set("Access-Control-Allow-Methods", "GET, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "X-API-Key")
			h.Set("Access-Control-Max-Age", "86400")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// gate enforces API keys and per-client quotas.
func (s *server) gate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ipID := "ip:" + rateKey(clientIP(r, s.cfg.TrustedProxies))
		lim, id := s.anon, ipID
		if key := apiKey(r); key != "" || s.cfg.RequireKey {
			idx, ok := s.keys.lookup(key)
			if !ok {
				// Failed attempts spend the caller's IP quota: no free key guessing.
				if allowed, wait := s.anon.allow(ipID); !allowed {
					tooMany(w, wait)
					return
				}
				msg := "invalid API key"
				if key == "" {
					msg = "API key required (X-API-Key header or key parameter)"
				}
				writeErr(w, http.StatusUnauthorized, msg)
				return
			}
			lim, id = s.keyed, "key:"+strconv.Itoa(idx)
		}
		if allowed, wait := lim.allow(id); !allowed {
			tooMany(w, wait)
			return
		}
		next.ServeHTTP(w, withClientID(r, id))
	})
}

func tooMany(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(wait)))
	writeErr(w, http.StatusTooManyRequests, "rate limit exceeded; retry later")
}

// ---------- /healthz, /openapi.json ----------

func (s *server) healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *server) openapi(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Write(api.OpenAPI)
}

// ---------- request parsing ----------

type badRequest string

func (b badRequest) Error() string { return string(b) }

// parseRequest reads the package and device options from a query. Device
// options follow internal/options, the same rules as the CLI flags.
func parseRequest(q url.Values) (string, apk.Options, error) {
	pkg, err := playurl.Parse(q.Get("url"))
	if err != nil {
		return "", apk.Options{}, badRequest("url: must be a Google Play app link or package name")
	}
	opt, err := options.Parse(q.Get("abi"), q.Get("sdk"), q.Get("dpi"), q.Get("vc"))
	if err != nil {
		return "", apk.Options{}, badRequest(err.Error())
	}
	return pkg, opt, nil
}

func (s *server) resolve(w http.ResponseWriter, r *http.Request) (*apk.Release, apk.Options, bool) {
	pkg, opt, err := parseRequest(r.URL.Query())
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return nil, opt, false
	}
	setLogPackage(r, pkg)
	// The deadline covers the Play lookup only; CDN streaming uses r.Context().
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.ResolveTimeout)
	rel, err := s.resolver.Resolve(ctx, pkg, opt)
	cancel()
	// Upstream error text can carry session identifiers, so only fixed
	// messages reach the (public) client.
	var retry *auth.RetryError
	switch {
	case err == nil:
		return rel, opt, true
	case errors.Is(err, apk.ErrNotFound):
		writeErr(w, http.StatusNotFound, apk.ErrNotFound.Error())
	case errors.Is(err, apk.ErrUnavailable):
		writeErr(w, http.StatusUnprocessableEntity, apk.ErrUnavailable.Error())
	case errors.As(err, &retry):
		s.unavailable(w, retry.RetryAt.Sub(s.cfg.Now()))
	case errors.Is(err, auth.ErrRateLimited):
		s.unavailable(w, upstreamRetryAfter)
	case errors.Is(err, context.DeadlineExceeded):
		writeErr(w, http.StatusGatewayTimeout, "google play did not answer in time")
	default:
		writeErr(w, http.StatusBadGateway, "google play request failed")
	}
	return nil, opt, false
}

func (s *server) unavailable(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(wait)))
	writeErr(w, http.StatusServiceUnavailable, "google play is rate limiting this server; retry later")
}

// ---------- /api/info ----------

type infoResponse struct {
	*apk.Release
	Format   string `json:"format"`   // "apk" or "apks"
	Download string `json:"download"` // relative link to /api/download
	// Device is the profile Google Play was shown; the same object as the
	// "device" field of the CLI's download manifest.
	Device *options.Device `json:"device,omitempty"`
}

func (s *server) info(w http.ResponseWriter, r *http.Request) {
	rel, opt, ok := s.resolve(w, r)
	if !ok {
		return
	}
	resp := infoResponse{
		Release:  rel,
		Format:   download.Format(rel),
		Download: "/api/download?" + downloadQuery(rel.Package, opt),
	}
	// The resolver already rejected options no device could have, so this
	// cannot normally fail; if it does, the field is left out.
	if d, err := options.Target(opt); err == nil {
		resp.Device = &d
	}
	writeJSON(w, http.StatusOK, resp)
}

func downloadQuery(pkg string, opt apk.Options) string {
	q := "url=" + url.QueryEscape(pkg)
	if opt.ABI != "" {
		q += "&abi=" + opt.ABI
	}
	if opt.SDK != 0 {
		q += "&sdk=" + strconv.Itoa(opt.SDK)
	}
	if opt.DPI != "" {
		q += "&dpi=" + opt.DPI
	}
	if opt.VersionCode != 0 {
		q += "&vc=" + strconv.Itoa(opt.VersionCode)
	}
	return q
}

// ---------- /api/download ----------

func (s *server) download(w http.ResponseWriter, r *http.Request) {
	// Taken before the Play lookup, so a client at its cap costs nothing upstream.
	release, status := s.slots.acquire(clientID(r))
	switch status {
	case http.StatusTooManyRequests:
		w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(busyRetryAfter)))
		writeErr(w, status, "too many downloads in progress for this client; retry later")
		return
	case http.StatusServiceUnavailable:
		w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(busyRetryAfter)))
		writeErr(w, status, "server is busy with other downloads; retry later")
		return
	}
	defer release()

	rel, _, ok := s.resolve(w, r)
	if !ok {
		return
	}
	if err := download.Check(rel); err != nil {
		if errors.Is(err, download.ErrNoFiles) {
			writeErr(w, http.StatusBadGateway, download.ErrNoFiles.Error())
		} else {
			writeErr(w, http.StatusBadGateway, download.ErrUnsafeName.Error())
		}
		return
	}
	// Open every upstream stream before writing anything, so failures can
	// still produce a clean 502 instead of a truncated download.
	bodies, err := download.Open(r.Context(), s.client, rel.Files)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error()) // names file + status, never the signed URL
		return
	}
	defer download.CloseAll(bodies)

	disp := fmt.Sprintf(`attachment; filename="%s"`, download.Filename(rel))
	if download.IsBundle(rel) {
		w.Header().Set("Content-Type", "application/zip")
	} else {
		w.Header().Set("Content-Type", "application/vnd.android.package-archive")
		if rel.Files[0].Size > 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(rel.Files[0].Size, 10))
		}
	}
	w.Header().Set("Content-Disposition", disp)
	// The status is sent before the files can be verified, so a mid-stream
	// error or checksum mismatch cannot become an error response. Instead the
	// tail of the body is withheld until every file has passed, and a failure
	// aborts the connection: the client sees a broken transfer, never a
	// complete but unverified file.
	//
	// Each write to the client has its own deadline, so a client that stops
	// reading cannot hold the download, its slot and the CDN stream forever.
	sw := &stallWriter{w: w, dl: http.NewResponseController(w), d: s.cfg.WriteStall, now: time.Now}
	hb := newHoldback(sw, holdbackSize)
	err = download.Write(hb, rel, bodies)
	if err == nil {
		err = hb.release()
	}
	if err != nil {
		setLogAbort(r, err)
		panic(http.ErrAbortHandler) // deferred release and CloseAll still run
	}
	sw.clear()
}

// ---------- helpers ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
