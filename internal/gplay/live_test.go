// SPDX-License-Identifier: GPL-3.0-or-later

//go:build live

package gplay

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/ryptozee/apkd/internal/apk"
	"github.com/ryptozee/apkd/internal/auth"
	"github.com/ryptozee/apkd/internal/device"
)

// liveTS registers one anonymous session per profile key and keeps it.
type liveTS struct {
	reg *Registrar
	mu  sync.Mutex
	m   map[string]auth.Session
	t   *testing.T
}

func (l *liveTS) Session(ctx context.Context, p device.Profile) (auth.Session, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s, ok := l.m[p.Key()]; ok {
		return s, nil
	}
	s, err := l.reg.Register(ctx, p, "en-US")
	if err != nil {
		return auth.Session{}, err
	}
	l.m[p.Key()] = s
	return s, nil
}

func (l *liveTS) Report(_ auth.Session, err error) {
	if err != nil {
		l.t.Logf("report: %v", err)
	}
}

// TestLiveResolve talks to real Google Play: APKD_LIVE=1 go test -tags live ./internal/gplay/
func TestLiveResolve(t *testing.T) {
	if os.Getenv("APKD_LIVE") != "1" {
		t.Skip("set APKD_LIVE=1 to talk to Google Play")
	}
	pkg := os.Getenv("APKD_LIVE_PKG")
	if pkg == "" {
		pkg = "com.github.android"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	hc := &http.Client{Timeout: 30 * time.Second}
	ts := &liveTS{reg: NewRegistrar(hc), m: map[string]auth.Session{}, t: t}
	c := New(ts, hc)

	// wantSplits are config split names the targeting must produce. They
	// only make sense for an app that ships ABI and density splits, as the
	// default package does.
	cases := []struct {
		opt        apk.Options
		wantSplits []string
	}{
		{apk.Options{}, []string{"split_config.arm64_v8a.apk", "split_config.xxhdpi.apk"}},
		{apk.Options{ABI: "armeabi-v7a", DPI: "xhdpi"}, []string{"split_config.armeabi_v7a.apk", "split_config.xhdpi.apk"}},
		{apk.Options{ABI: "x86_64"}, []string{"split_config.x86_64.apk"}},
		{apk.Options{ABI: "x86", DPI: "hdpi"}, []string{"split_config.x86.apk", "split_config.hdpi.apk"}},
	}
	var latest *apk.Release
	for _, tc := range cases {
		rel, err := c.Resolve(ctx, pkg, tc.opt)
		if err != nil {
			t.Fatalf("%+v: %v", tc.opt, err)
		}
		logRelease(t, tc.opt, rel)
		if rel.VersionCode == 0 || len(rel.Files) == 0 || rel.Files[0].Name != "base.apk" {
			t.Fatalf("incomplete release")
		}
		if os.Getenv("APKD_LIVE_PKG") == "" {
			for _, want := range tc.wantSplits {
				if !hasFile(rel, want) {
					t.Errorf("%+v: Play did not deliver %s", tc.opt, want)
				}
			}
		}
		if latest == nil {
			latest = rel
		}
	}

	// An older version code. Play may serve it or refuse it; a refusal is
	// logged and skipped, as it depends on what Play still holds.
	t.Run("older version", func(t *testing.T) {
		vc := latest.VersionCode - 8
		if s := os.Getenv("APKD_LIVE_VC"); s != "" {
			vc, _ = strconv.Atoi(s)
		}
		opt := apk.Options{VersionCode: vc}
		rel, err := c.Resolve(ctx, pkg, opt)
		if errors.Is(err, apk.ErrNotFound) || errors.Is(err, apk.ErrUnavailable) {
			t.Skipf("Play refused vc %d: %v", vc, err)
		}
		if err != nil {
			t.Fatalf("vc %d: %v", vc, err)
		}
		logRelease(t, opt, rel)
		if rel.VersionCode != vc {
			t.Fatalf("asked for vc %d, release says %d", vc, rel.VersionCode)
		}
		if rel.Files[0].Size == latest.Files[0].Size {
			t.Logf("  base.apk has the latest version's size; Play may have served the latest build")
		}
	})
}

// logRelease logs what was resolved. Never log URLs, cookies or session ids.
func logRelease(t *testing.T, opt apk.Options, rel *apk.Release) {
	t.Helper()
	t.Logf("%+v: %s %q by %q, vc %d (%s), %d files", opt, rel.Package, rel.Title, rel.Developer, rel.VersionCode, rel.VersionName, len(rel.Files))
	cookies := 0
	for _, f := range rel.Files {
		if f.Header.Get("Cookie") != "" {
			cookies++
		}
		t.Logf("  %s %s size=%d sha256=%t", f.Type, f.Name, f.Size, f.SHA256 != "")
	}
	t.Logf("  files carrying a download cookie: %d", cookies)
}

func hasFile(rel *apk.Release, name string) bool {
	for _, f := range rel.Files {
		if f.Name == name {
			return true
		}
	}
	return false
}
