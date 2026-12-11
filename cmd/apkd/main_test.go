// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ryptozee/apkd/internal/server"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestParseConfigDefaults(t *testing.T) {
	c, err := parseConfig(nil, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.addr != "127.0.0.1:8080" {
		t.Fatalf("addr = %q, must default to localhost", c.addr)
	}
	if c.anon != server.DefaultAnonymous || c.keyed != server.DefaultKeyed {
		t.Fatalf("limits = %+v / %+v", c.anon, c.keyed)
	}
	if c.resolveTimeout != 30*time.Second || c.sessionTTL != 8*time.Hour || c.locale != "en-US" {
		t.Fatalf("defaults: %+v", c)
	}
	if c.cdn.IdleRead <= 0 || c.cdn.Total != 0 {
		t.Fatalf("CDN client must have an idle-read timeout and no total cap: %+v", c.cdn)
	}
	if c.google.Total <= 0 {
		t.Fatalf("Google client needs a total timeout: %+v", c.google)
	}
	if c.requireKey || c.keysFile != "" || len(c.trusted) != 0 {
		t.Fatalf("keys/proxies must be off by default: %+v", c)
	}
	if c.maxDownloads != server.DefaultMaxDownloads || c.maxClientDownloads != server.DefaultMaxClientDownloads ||
		c.writeStall != server.DefaultWriteStall {
		t.Fatalf("download limits: %d %d %v", c.maxDownloads, c.maxClientDownloads, c.writeStall)
	}
}

func TestParseConfigEnvAndFlags(t *testing.T) {
	e := env(map[string]string{
		"APKD_ADDR":                "0.0.0.0:9000",
		"APKD_RATE":                "12",
		"APKD_BURST":               "3",
		"APKD_KEY_RATE":            "600",
		"APKD_KEY_BURST":           "100",
		"APKD_KEYS_FILE":           "/etc/apkd/keys",
		"APKD_REQUIRE_KEY":         "true",
		"APKD_TRUSTED_PROXIES":     "10.0.0.0/8, 192.0.2.7",
		"APKD_RESOLVE_TIMEOUT":     "45s",
		"APKD_CDN_IDLE_TIMEOUT":    "2m",
		"APKD_SESSIONS":            "4",
		"APKD_MAX_DOWNLOADS":       "20",
		"APKD_WRITE_STALL_TIMEOUT": "90s",
	})
	c, err := parseConfig([]string{"-addr", ":7000", "-burst", "5", "-max-client-downloads", "2"}, e)
	if err != nil {
		t.Fatal(err)
	}
	if c.addr != ":7000" {
		t.Fatalf("flag must override env: addr = %q", c.addr)
	}
	if c.anon != (server.Limit{PerMinute: 12, Burst: 5}) || c.keyed != (server.Limit{PerMinute: 600, Burst: 100}) {
		t.Fatalf("limits = %+v / %+v", c.anon, c.keyed)
	}
	if c.keysFile != "/etc/apkd/keys" || !c.requireKey || c.sessions != 4 {
		t.Fatalf("cfg = %+v", c)
	}
	want := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("192.0.2.7/32")}
	if len(c.trusted) != 2 || c.trusted[0] != want[0] || c.trusted[1] != want[1] {
		t.Fatalf("trusted = %v", c.trusted)
	}
	if c.resolveTimeout != 45*time.Second || c.cdn.IdleRead != 2*time.Minute {
		t.Fatalf("timeouts: %v %v", c.resolveTimeout, c.cdn.IdleRead)
	}
	if c.maxDownloads != 20 || c.maxClientDownloads != 2 || c.writeStall != 90*time.Second {
		t.Fatalf("download limits: %d %d %v", c.maxDownloads, c.maxClientDownloads, c.writeStall)
	}
}

func TestParseConfigErrors(t *testing.T) {
	cases := []struct {
		args []string
		env  map[string]string
	}{
		{[]string{"-nope"}, nil},
		{nil, map[string]string{"APKD_RATE": "fast"}},
		{nil, map[string]string{"APKD_RESOLVE_TIMEOUT": "soon"}},
		{nil, map[string]string{"APKD_REQUIRE_KEY": "maybe"}},
		{nil, map[string]string{"APKD_TRUSTED_PROXIES": "not-a-cidr"}},
		{[]string{"-require-key"}, nil}, // required keys but no keys file
		{[]string{"extra"}, nil},
	}
	for _, tc := range cases {
		if _, err := parseConfig(tc.args, env(tc.env)); err == nil {
			t.Errorf("parseConfig(%v, %v): want error", tc.args, tc.env)
		}
	}
}

func TestLoadKeys(t *testing.T) {
	p := filepath.Join(t.TempDir(), "keys.txt")
	os.WriteFile(p, []byte("# comment\nalpha\n\n  beta  \r\n#gamma\n"), 0o600)
	keys, err := loadKeys(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 || keys[0] != "alpha" || keys[1] != "beta" {
		t.Fatalf("keys = %q", keys)
	}
	if _, err := loadKeys(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing file must error")
	}
	empty := filepath.Join(t.TempDir(), "empty")
	os.WriteFile(empty, []byte("# none\n"), 0o600)
	if _, err := loadKeys(empty); err == nil {
		t.Fatal("a keys file with no keys must error")
	}
}

func TestServeEndToEndAndGracefulShutdown(t *testing.T) {
	keysPath := filepath.Join(t.TempDir(), "keys.txt")
	os.WriteFile(keysPath, []byte("top-secret-key-value\n"), 0o600)
	cfg, err := parseConfig([]string{"-keys-file", keysPath}, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	keys, err := loadKeys(cfg.keysFile)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, keys, ln, &logs) }()

	base := "http://" + ln.Addr().String()
	resp, err := http.Get(base + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	var h map[string]string
	json.NewDecoder(resp.Body).Decode(&h)
	resp.Body.Close()
	if resp.StatusCode != 200 || h["status"] != "ok" {
		t.Fatalf("healthz: %d %v", resp.StatusCode, h)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve returned %v after shutdown", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not shut down")
	}
	if strings.Contains(logs.String(), "top-secret-key-value") {
		t.Fatalf("logs leak an API key:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "listening") {
		t.Fatalf("expected a startup log line:\n%s", logs.String())
	}
}

func TestRunRejectsBadConfig(t *testing.T) {
	err := run(context.Background(), []string{"-keys-file", "/definitely/not/here"}, env(nil), io.Discard, io.Discard)
	if err == nil {
		t.Fatal("want error for missing keys file")
	}
	err = run(context.Background(), []string{"-bogus"}, env(nil), io.Discard, io.Discard)
	if err == nil || errors.Is(err, context.Canceled) {
		t.Fatalf("want flag error, got %v", err)
	}
}

func TestParseConfigHelpListsFlagsAndEnv(t *testing.T) {
	_, err := parseConfig([]string{"-h"}, env(nil))
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("err = %v, want flag.ErrHelp", err)
	}
	for _, s := range []string{"-addr", "APKD_ADDR", "-keys-file", "-cdn-idle-timeout"} {
		if !strings.Contains(err.Error(), s) {
			t.Fatalf("usage missing %q:\n%s", s, err)
		}
	}
}
