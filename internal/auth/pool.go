// SPDX-License-Identifier: GPL-3.0-or-later

package auth

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ryptozee/apkd/internal/device"
)

// Config tunes a Pool. Zero values take the defaults documented per field.
type Config struct {
	SessionsPerProfile int              // max sessions per profile Key; default 2
	TTL                time.Duration    // session lifetime; default 8h
	Locale             string           // passed to Register; default "en-US"
	BackoffBase        time.Duration    // first 429 backoff; default 30s
	BackoffMax         time.Duration    // backoff cap; default 15m
	RegisterTimeout    time.Duration    // deadline for one registration; default 30s
	Now                func() time.Time // clock; default time.Now
}

func (c Config) withDefaults() Config {
	if c.SessionsPerProfile < 1 {
		c.SessionsPerProfile = 2
	}
	if c.TTL <= 0 {
		c.TTL = 8 * time.Hour
	}
	if c.Locale == "" {
		c.Locale = "en-US"
	}
	if c.BackoffBase <= 0 {
		c.BackoffBase = 30 * time.Second
	}
	if c.BackoffMax < c.BackoffBase {
		c.BackoffMax = max(15*time.Minute, c.BackoffBase)
	}
	if c.RegisterTimeout <= 0 {
		c.RegisterTimeout = 30 * time.Second
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return c
}

// RetryError reports that every session for a profile is backed off. It
// unwraps to ErrRateLimited; RetryAt is the earliest time one becomes usable.
type RetryError struct {
	RetryAt time.Time
}

func (e *RetryError) Error() string {
	return fmt.Sprintf("%v: all sessions backed off until %s", ErrRateLimited, e.RetryAt.UTC().Format(time.RFC3339))
}

func (e *RetryError) Unwrap() error { return ErrRateLimited }

// Pool is a TokenSource that keeps up to N anonymous device sessions per
// device profile, mints them lazily through a Registrar, rotates among the
// healthy ones round-robin and backs off sessions Play rate-limits.
type Pool struct {
	reg Registrar
	cfg Config

	mu   sync.Mutex
	sets map[string]*sessionSet
}

type sessionSet struct {
	entries []*entry
	next    int   // round-robin cursor
	mint    *mint // in-flight registration, nil if none
}

type entry struct {
	s        Session
	failures int       // consecutive 429s
	until    time.Time // backed off until (zero = healthy)
}

// mint is a single in-flight registration shared by every caller that needs it.
type mint struct {
	done    chan struct{}
	s       Session
	err     error
	waiters int // callers waiting besides the one that started it (for tests)
}

var _ TokenSource = (*Pool)(nil)

// NewPool returns a Pool that registers devices with r. It registers nothing
// until Session is first called.
func NewPool(r Registrar, cfg Config) *Pool {
	return &Pool{reg: r, cfg: cfg.withDefaults(), sets: map[string]*sessionSet{}}
}

// Session returns a live session for p. It grows the profile's set up to
// SessionsPerProfile, sharing one registration among concurrent callers.
func (p *Pool) Session(ctx context.Context, prof device.Profile) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	key := prof.Key()

	p.mu.Lock()
	set := p.set(key)
	now := p.cfg.Now()
	set.purgeExpired(now)

	healthy := set.pickHealthy(now)
	full := len(set.entries) >= p.cfg.SessionsPerProfile

	var m *mint
	switch {
	case set.mint != nil && healthy != nil:
		// Someone is already growing the set; don't wait for them.
		p.mu.Unlock()
		return healthy.s, nil
	case set.mint != nil:
		// Nothing usable: share the in-flight registration's result.
		m = set.mint
		m.waiters++
		p.mu.Unlock()
	case !full:
		m = &mint{done: make(chan struct{})}
		set.mint = m
		p.mu.Unlock()
		go p.register(ctx, key, prof, m)
	case healthy != nil:
		p.mu.Unlock()
		return healthy.s, nil
	default:
		err := &RetryError{RetryAt: set.earliestRetry()}
		p.mu.Unlock()
		return Session{}, err
	}

	select {
	case <-m.done:
		if m.err != nil {
			return Session{}, m.err
		}
		return m.s, nil
	case <-ctx.Done():
		return Session{}, ctx.Err()
	}
}

// register runs one registration detached from the starting caller's
// cancellation (others may be waiting on it), bounded by RegisterTimeout.
func (p *Pool) register(ctx context.Context, key string, prof device.Profile, m *mint) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.cfg.RegisterTimeout)
	defer cancel()
	s, err := p.reg.Register(rctx, prof, p.cfg.Locale)

	p.mu.Lock()
	set := p.set(key)
	set.mint = nil
	if err != nil {
		m.err = fmt.Errorf("auth: registering device %q: %w", prof.Name, err)
	} else {
		s.Expires = p.cfg.Now().Add(p.cfg.TTL)
		if s.Locale == "" {
			s.Locale = p.cfg.Locale
		}
		set.entries = append(set.entries, &entry{s: s})
		m.s = s
	}
	p.mu.Unlock()
	close(m.done)
}

// Report records the outcome of a request made with s.
func (p *Pool) Report(s Session, err error) {
	unauthorized := errors.Is(err, ErrUnauthorized)
	limited := errors.Is(err, ErrRateLimited)
	if err != nil && !unauthorized && !limited {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	set, ok := p.sets[s.Profile.Key()]
	if !ok {
		return
	}
	i := set.find(s)
	if i < 0 {
		return
	}
	e := set.entries[i]
	switch {
	case err == nil:
		e.failures, e.until = 0, time.Time{}
	case unauthorized:
		set.entries = append(set.entries[:i], set.entries[i+1:]...)
	case limited:
		e.failures++
		e.until = p.cfg.Now().Add(p.backoff(e.failures))
	}
}

// backoff returns base*2^(n-1), capped at BackoffMax without overflowing.
func (p *Pool) backoff(n int) time.Duration {
	d := p.cfg.BackoffBase
	for i := 1; i < n; i++ {
		if d >= p.cfg.BackoffMax/2 {
			return p.cfg.BackoffMax
		}
		d *= 2
	}
	return min(d, p.cfg.BackoffMax)
}

// set returns the session set for key, creating it. Caller holds p.mu.
func (p *Pool) set(key string) *sessionSet {
	set, ok := p.sets[key]
	if !ok {
		set = &sessionSet{}
		p.sets[key] = set
	}
	return set
}

func (s *sessionSet) purgeExpired(now time.Time) {
	kept := s.entries[:0]
	for _, e := range s.entries {
		if now.Before(e.s.Expires) {
			kept = append(kept, e)
		}
	}
	clear(s.entries[len(kept):])
	s.entries = kept
}

// pickHealthy returns the next healthy entry round-robin, or nil.
func (s *sessionSet) pickHealthy(now time.Time) *entry {
	n := len(s.entries)
	for i := 0; i < n; i++ {
		idx := (s.next + i) % n
		if e := s.entries[idx]; !now.Before(e.until) {
			s.next = idx + 1
			return e
		}
	}
	return nil
}

func (s *sessionSet) earliestRetry() time.Time {
	var t time.Time
	for _, e := range s.entries {
		if t.IsZero() || e.until.Before(t) {
			t = e.until
		}
	}
	return t
}

func (s *sessionSet) find(sess Session) int {
	for i, e := range s.entries {
		if e.s.GSFID == sess.GSFID && e.s.DeviceConfigToken == sess.DeviceConfigToken {
			return i
		}
	}
	return -1
}

// waiters and inflight expose mint state to same-package tests.
func (p *Pool) waiters(key string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if set, ok := p.sets[key]; ok && set.mint != nil {
		return set.mint.waiters
	}
	return 0
}

func (p *Pool) inflight(key string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if set, ok := p.sets[key]; ok && set.mint != nil {
		return 1
	}
	return 0
}
