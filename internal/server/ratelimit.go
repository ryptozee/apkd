// SPDX-License-Identifier: GPL-3.0-or-later

package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Limit is a token-bucket quota: PerMinute tokens refill per minute, up to
// Burst. PerMinute < 0 disables limiting; zero values take defaults.
type Limit struct {
	PerMinute float64
	Burst     int
}

func (l Limit) disabled() bool { return l.PerMinute < 0 }

func (l Limit) withDefaults(def Limit) Limit {
	if l.PerMinute == 0 {
		l.PerMinute = def.PerMinute
	}
	if l.Burst <= 0 {
		l.Burst = def.Burst
	}
	return l
}

// limiter keeps one token bucket per client id, with at most max buckets.
type limiter struct {
	lim  Limit
	rate float64 // tokens per second
	max  int
	now  func() time.Time

	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newLimiter(lim Limit, max int, now func() time.Time) *limiter {
	return &limiter{lim: lim, rate: lim.PerMinute / 60, max: max, now: now, buckets: map[string]*bucket{}}
}

// allow takes one token for id. If none is available it returns false and
// how long until one is.
func (l *limiter) allow(id string) (bool, time.Duration) {
	if l.lim.disabled() {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, ok := l.buckets[id]
	if !ok {
		if len(l.buckets) >= l.max {
			l.evict(now)
		}
		b = &bucket{tokens: float64(l.lim.Burst), last: now}
		l.buckets[id] = b
	}
	l.refill(b, now)
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := time.Duration((1 - b.tokens) / l.rate * float64(time.Second))
	return false, wait
}

func (l *limiter) refill(b *bucket, now time.Time) {
	if el := now.Sub(b.last).Seconds(); el > 0 {
		b.tokens = math.Min(float64(l.lim.Burst), b.tokens+el*l.rate)
	}
	b.last = now
}

// evict drops idle buckets (fully refilled, so indistinguishable from a new
// one). If none are idle it drops the least recently used. Caller holds mu.
func (l *limiter) evict(now time.Time) {
	var oldestID string
	var oldest time.Time
	for id, b := range l.buckets {
		if b.tokens+now.Sub(b.last).Seconds()*l.rate >= float64(l.lim.Burst) {
			delete(l.buckets, id)
			continue
		}
		if oldestID == "" || b.last.Before(oldest) {
			oldestID, oldest = id, b.last
		}
	}
	if len(l.buckets) >= l.max && oldestID != "" {
		delete(l.buckets, oldestID)
	}
}

func (l *limiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// retryAfterSeconds renders d as a Retry-After value: whole seconds, rounded up, at least 1.
func retryAfterSeconds(d time.Duration) int {
	s := int(math.Ceil(d.Seconds()))
	return max(s, 1)
}

// ---------- API keys ----------

// keyStore holds SHA-256 digests of the configured API keys and compares in
// constant time against all of them.
type keyStore struct {
	digests [][sha256.Size]byte
}

func newKeyStore(keys []string) *keyStore {
	ks := &keyStore{}
	for _, k := range keys {
		if k = strings.TrimSpace(k); k != "" {
			ks.digests = append(ks.digests, sha256.Sum256([]byte(k)))
		}
	}
	return ks
}

func (ks *keyStore) enabled() bool { return len(ks.digests) > 0 }

// lookup returns the index of key in the store. It checks every key, so the
// time taken does not reveal which (or whether a prefix) matched.
func (ks *keyStore) lookup(key string) (int, bool) {
	d := sha256.Sum256([]byte(key))
	found, idx := 0, 0
	for i := range ks.digests {
		eq := subtle.ConstantTimeCompare(d[:], ks.digests[i][:])
		idx = subtle.ConstantTimeSelect(eq, i, idx)
		found |= eq
	}
	return idx, found == 1 && key != ""
}

// apiKey returns the key a request presents (header first, then ?key=).
func apiKey(r *http.Request) string {
	if k := r.Header.Get("X-API-Key"); k != "" {
		return k
	}
	return r.URL.Query().Get("key")
}

// ---------- client IP ----------

// clientIP returns the caller's IP. X-Forwarded-For is honoured only when the
// direct peer is a trusted proxy; then the rightmost untrusted hop wins, so a
// client cannot spoof its address by prepending entries.
func clientIP(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	peer = peer.Unmap()
	if !isTrusted(peer, trusted) {
		return peer.String()
	}
	var hops []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(v, ",")...)
	}
	client := peer
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break // malformed chain: stop at the last address we could verify
		}
		client = a.Unmap()
		if !isTrusted(client, trusted) {
			break
		}
	}
	return client.String()
}

func isTrusted(a netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// rateKey is the quota bucket for a client IP. IPv4 addresses count
// individually. IPv6 addresses count per /64, the block a single user or
// host normally holds, so rotating through it does not escape the limit.
func rateKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || !a.Is6() || a.Is4In6() {
		return ip
	}
	return netip.PrefixFrom(a, 64).Masked().String()
}
