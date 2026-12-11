// SPDX-License-Identifier: GPL-3.0-or-later

package auth

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/ryptozee/apkd/internal/device"
)

// ---------- fakes ----------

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

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type fakeRegistrar struct {
	mu      sync.Mutex
	calls   int
	locales []string
	err     error
	block   chan struct{} // if non-nil, Register waits for it to close (or ctx)
}

func (f *fakeRegistrar) Register(ctx context.Context, p device.Profile, locale string) (Session, error) {
	f.mu.Lock()
	f.calls++
	n := f.calls
	f.locales = append(f.locales, locale)
	block, err := f.block, f.err
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return Session{}, ctx.Err()
		}
	}
	if err != nil {
		return Session{}, err
	}
	return Session{
		Profile:           p,
		Locale:            locale,
		GSFID:             fmt.Sprintf("gsf%d", n),
		DeviceConfigToken: fmt.Sprintf("dct%d", n),
	}, nil
}

func (f *fakeRegistrar) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func profile(name string) device.Profile {
	return device.Profile{Name: name, Props: map[string]string{"Platforms": "arm64-v8a", "Build.VERSION.SDK_INT": "34", "Screen.Density": "420"}}
}

func newTestPool(r Registrar, c *fakeClock, n int) *Pool {
	return NewPool(r, Config{
		SessionsPerProfile: n,
		TTL:                time.Hour,
		Now:                c.Now,
		BackoffBase:        time.Second,
		BackoffMax:         time.Minute,
	})
}

func mustSession(t *testing.T, p *Pool, prof device.Profile) Session {
	t.Helper()
	s, err := p.Session(context.Background(), prof)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	return s
}

// ---------- tests ----------

func TestPoolImplementsTokenSource(t *testing.T) {
	var _ TokenSource = (*Pool)(nil)
}

func TestPoolMintsLazilyAndSetsExpiryAndLocale(t *testing.T) {
	r, c := &fakeRegistrar{}, newClock()
	p := newTestPool(r, c, 1)
	if r.Calls() != 0 {
		t.Fatal("NewPool must not register eagerly")
	}
	s := mustSession(t, p, profile("a"))
	if r.Calls() != 1 {
		t.Fatalf("calls = %d, want 1", r.Calls())
	}
	if want := c.Now().Add(time.Hour); !s.Expires.Equal(want) {
		t.Fatalf("Expires = %v, want %v", s.Expires, want)
	}
	if s.Locale != "en-US" || r.locales[0] != "en-US" {
		t.Fatalf("locale = %q, want default en-US", s.Locale)
	}
	// Cached: a second call reuses the session.
	s2 := mustSession(t, p, profile("a"))
	if r.Calls() != 1 || s2.GSFID != s.GSFID {
		t.Fatalf("expected cached session, calls=%d", r.Calls())
	}
}

func TestPoolDefaults(t *testing.T) {
	p := NewPool(&fakeRegistrar{}, Config{})
	if p.cfg.TTL != 8*time.Hour || p.cfg.Locale != "en-US" || p.cfg.SessionsPerProfile < 1 ||
		p.cfg.BackoffBase <= 0 || p.cfg.BackoffMax < p.cfg.BackoffBase || p.cfg.Now == nil || p.cfg.RegisterTimeout <= 0 {
		t.Fatalf("bad defaults: %+v", p.cfg)
	}
}

func TestPoolKeysByProfile(t *testing.T) {
	r, c := &fakeRegistrar{}, newClock()
	p := newTestPool(r, c, 1)
	a := mustSession(t, p, profile("a"))
	b := mustSession(t, p, profile("b"))
	if r.Calls() != 2 || a.GSFID == b.GSFID {
		t.Fatalf("profiles must not share sessions (calls=%d)", r.Calls())
	}
	if b.Profile.Name != "b" {
		t.Fatalf("session profile = %q", b.Profile.Name)
	}
}

func TestPoolGrowsToNThenRotatesRoundRobin(t *testing.T) {
	r, c := &fakeRegistrar{}, newClock()
	p := newTestPool(r, c, 3)
	seen := map[string]int{}
	for i := 0; i < 9; i++ {
		seen[mustSession(t, p, profile("a")).GSFID]++
	}
	if r.Calls() != 3 {
		t.Fatalf("calls = %d, want exactly N=3", r.Calls())
	}
	for id, n := range seen {
		if n != 3 {
			t.Fatalf("uneven rotation: %v (id %s)", seen, id)
		}
	}
}

func TestPoolConcurrentColdCallsShareOneRegistration(t *testing.T) {
	const callers = 10
	r, c := &fakeRegistrar{block: make(chan struct{})}, newClock()
	p := newTestPool(r, c, 3) // N>1: waiters must not start further mints
	prof := profile("a")

	var wg sync.WaitGroup
	results := make(chan Session, callers)
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := p.Session(context.Background(), prof)
			if err != nil {
				errs <- err
				return
			}
			results <- s
		}()
	}
	// Deterministic: wait until one caller minted and the rest are waiting.
	for p.waiters(prof.Key()) != callers-1 {
		runtime.Gosched()
	}
	close(r.block)
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if r.Calls() != 1 {
		t.Fatalf("Register calls = %d, want 1", r.Calls())
	}
	for s := range results {
		if s.GSFID != "gsf1" {
			t.Fatalf("got %q, want shared gsf1", s.GSFID)
		}
	}
}

func TestPoolReMintsExpiredSessions(t *testing.T) {
	r, c := &fakeRegistrar{}, newClock()
	p := newTestPool(r, c, 1)
	s1 := mustSession(t, p, profile("a"))
	c.Advance(time.Hour) // now == Expires: expired
	s2 := mustSession(t, p, profile("a"))
	if r.Calls() != 2 || s1.GSFID == s2.GSFID {
		t.Fatalf("expired session must be re-minted (calls=%d)", r.Calls())
	}
	if !s2.Expires.Equal(c.Now().Add(time.Hour)) {
		t.Fatalf("Expires = %v", s2.Expires)
	}
}

func TestPoolReportUnauthorizedDropsSession(t *testing.T) {
	r, c := &fakeRegistrar{}, newClock()
	p := newTestPool(r, c, 1)
	s1 := mustSession(t, p, profile("a"))
	p.Report(s1, fmt.Errorf("delivery: %w", ErrUnauthorized))
	s2 := mustSession(t, p, profile("a"))
	if s2.GSFID == s1.GSFID || r.Calls() != 2 {
		t.Fatalf("401 session must be dropped and replaced (calls=%d)", r.Calls())
	}
}

func TestPoolReportOtherErrorsIgnored(t *testing.T) {
	r, c := &fakeRegistrar{}, newClock()
	p := newTestPool(r, c, 1)
	s1 := mustSession(t, p, profile("a"))
	p.Report(s1, errors.New("boom"))
	if s2 := mustSession(t, p, profile("a")); s2.GSFID != s1.GSFID || r.Calls() != 1 {
		t.Fatal("unrelated errors must not affect the session")
	}
	// Reporting unknown sessions is harmless.
	p.Report(Session{Profile: profile("zzz"), GSFID: "nope"}, ErrUnauthorized)
	p.Report(Session{Profile: profile("a"), GSFID: "nope"}, ErrRateLimited)
	if s3 := mustSession(t, p, profile("a")); s3.GSFID != s1.GSFID {
		t.Fatal("unknown session report affected pool")
	}
}

func TestPoolRateLimitBackoffAndRetryError(t *testing.T) {
	r, c := &fakeRegistrar{}, newClock()
	p := newTestPool(r, c, 1)
	s := mustSession(t, p, profile("a"))

	p.Report(s, fmt.Errorf("x: %w", ErrRateLimited))
	_, err := p.Session(context.Background(), profile("a"))
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v, want ErrRateLimited", err)
	}
	var re *RetryError
	if !errors.As(err, &re) {
		t.Fatalf("err %T does not carry a RetryError", err)
	}
	if want := c.Now().Add(time.Second); !re.RetryAt.Equal(want) {
		t.Fatalf("RetryAt = %v, want %v (base backoff)", re.RetryAt, want)
	}
	if r.Calls() != 1 {
		t.Fatal("full pool must not mint while backed off")
	}

	c.Advance(time.Second)
	if got := mustSession(t, p, profile("a")); got.GSFID != s.GSFID {
		t.Fatal("session should be usable after backoff elapses")
	}
}

func TestPoolBackoffIsExponentialCappedAndResetBySuccess(t *testing.T) {
	r, c := &fakeRegistrar{}, newClock()
	p := newTestPool(r, c, 1)
	s := mustSession(t, p, profile("a"))

	retryIn := func() time.Duration {
		t.Helper()
		_, err := p.Session(context.Background(), profile("a"))
		var re *RetryError
		if !errors.As(err, &re) {
			t.Fatalf("want RetryError, got %v", err)
		}
		return re.RetryAt.Sub(c.Now())
	}

	want := []time.Duration{1, 2, 4, 8, 16, 32, 60, 60}
	for i, w := range want {
		p.Report(s, ErrRateLimited)
		if got := retryIn(); got != w*time.Second {
			t.Fatalf("failure %d: backoff %v, want %v", i+1, got, w*time.Second)
		}
	}
	// Many failures must never overflow into a negative/zero backoff.
	for i := 0; i < 200; i++ {
		p.Report(s, ErrRateLimited)
	}
	if got := retryIn(); got != time.Minute {
		t.Fatalf("after 200 failures backoff = %v, want cap", got)
	}

	c.Advance(time.Minute)
	p.Report(s, nil) // success resets
	p.Report(s, ErrRateLimited)
	if got := retryIn(); got != time.Second {
		t.Fatalf("after success, backoff = %v, want base", got)
	}
}

func TestPoolMintsReplacementWhenBackedOffButNotFull(t *testing.T) {
	r, c := &fakeRegistrar{}, newClock()
	p := newTestPool(r, c, 2)
	s1 := mustSession(t, p, profile("a"))
	s2 := mustSession(t, p, profile("a"))
	p.Report(s1, ErrRateLimited)
	p.Report(s2, ErrRateLimited)
	p.Report(s2, ErrRateLimited)
	// Full and all backed off: earliest retry time is s1's (1s).
	_, err := p.Session(context.Background(), profile("a"))
	var re *RetryError
	if !errors.As(err, &re) || !re.RetryAt.Equal(c.Now().Add(time.Second)) {
		t.Fatalf("want earliest RetryAt, got %v", err)
	}
	// Drop one: now not full, so a new device is minted.
	p.Report(s2, ErrUnauthorized)
	s3 := mustSession(t, p, profile("a"))
	if s3.GSFID == s1.GSFID || s3.GSFID == s2.GSFID || r.Calls() != 3 {
		t.Fatalf("want fresh mint, got %q (calls=%d)", s3.GSFID, r.Calls())
	}
}

func TestPoolSkipsBackedOffInRotation(t *testing.T) {
	r, c := &fakeRegistrar{}, newClock()
	p := newTestPool(r, c, 2)
	s1 := mustSession(t, p, profile("a"))
	s2 := mustSession(t, p, profile("a"))
	p.Report(s1, ErrRateLimited)
	for i := 0; i < 4; i++ {
		if got := mustSession(t, p, profile("a")); got.GSFID != s2.GSFID {
			t.Fatalf("got backed-off session %q", got.GSFID)
		}
	}
}

func TestPoolRegistrationErrorPropagatesWrapped(t *testing.T) {
	sentinel := errors.New("checkin failed")
	r, c := &fakeRegistrar{err: sentinel}, newClock()
	p := newTestPool(r, c, 1)
	_, err := p.Session(context.Background(), profile("a"))
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want wrapped sentinel", err)
	}
	// The failed mint must not stick: next call retries.
	r.mu.Lock()
	r.err = nil
	r.mu.Unlock()
	if _, err := p.Session(context.Background(), profile("a")); err != nil || r.Calls() != 2 {
		t.Fatalf("retry after failure: err=%v calls=%d", err, r.Calls())
	}
}

func TestPoolRespectsContextCancellation(t *testing.T) {
	r, c := &fakeRegistrar{block: make(chan struct{})}, newClock()
	defer close(r.block)
	p := newTestPool(r, c, 1)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Session(ctx, profile("a")); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}

	// A waiter on an in-flight mint can give up independently.
	ctx2, cancel2 := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := p.Session(ctx2, profile("b")); done <- err }()
	for p.inflight(profile("b").Key()) == 0 {
		runtime.Gosched()
	}
	cancel2()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestPoolRegisterTimeoutFreesMintSlot(t *testing.T) {
	r, c := &fakeRegistrar{block: make(chan struct{})}, newClock()
	defer close(r.block)
	p := NewPool(r, Config{Now: c.Now, RegisterTimeout: time.Millisecond})
	_, err := p.Session(context.Background(), profile("a"))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want DeadlineExceeded from register timeout", err)
	}
	if p.inflight(profile("a").Key()) != 0 {
		t.Fatal("in-flight mint not cleared after failure")
	}
}

func TestRetryErrorMessage(t *testing.T) {
	e := &RetryError{RetryAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	if e.Error() == "" || !errors.Is(e, ErrRateLimited) {
		t.Fatal("RetryError must describe itself and unwrap to ErrRateLimited")
	}
}
