// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"runtime/debug"
	"strings"
	"testing"
)

func TestVersionString(t *testing.T) {
	info := func(v string, settings ...debug.BuildSetting) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Path: "github.com/ryptozee/apkd", Version: v}, Settings: settings}
	}
	rev := debug.BuildSetting{Key: "vcs.revision", Value: "f86c670aabbccddeeff00112233445566778899"}
	dirty := debug.BuildSetting{Key: "vcs.modified", Value: "true"}
	clean := debug.BuildSetting{Key: "vcs.modified", Value: "false"}
	cases := []struct {
		name   string
		ldflag string
		bi     *debug.BuildInfo
		ok     bool
		want   string
	}{
		{"ldflags win", "v1.2.3", info("v0.1.0", rev), true, "v1.2.3"},
		{"go install @version", "", info("v0.1.0"), true, "v0.1.0"},
		{"pseudo-version from a git build", "", info("v0.0.0-20261210091500-f86c670aabbc+dirty", rev), true, "v0.0.0-20261210091500-f86c670aabbc+dirty"},
		{"devel with revision", "", info("(devel)", rev, clean), true, "dev+f86c670aabbc"},
		{"devel, modified tree", "", info("(devel)", rev, dirty), true, "dev+f86c670aabbc.dirty"},
		{"devel, no vcs", "", info("(devel)"), true, "dev"},
		{"no build info", "", nil, false, "dev"},
	}
	for _, tc := range cases {
		if got := versionString(tc.ldflag, tc.bi, tc.ok); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestRunVersionPrintsAndExits(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"-version"}, env(nil), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	out := stdout.String()
	if !strings.HasPrefix(out, "apkd ") || !strings.HasSuffix(out, "\n") || strings.Count(out, "\n") != 1 {
		t.Fatalf("stdout = %q, want one line `apkd <version>`", out)
	}
	if strings.TrimSpace(strings.TrimPrefix(out, "apkd ")) == "" {
		t.Fatalf("empty version: %q", out)
	}
}

func TestHelpShowsDownloadUsageFirst(t *testing.T) {
	_, err := parseConfig([]string{"-h"}, env(nil))
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("err = %v", err)
	}
	usage := err.Error()
	// The synopsis, then one line per flag: download, device, then server.
	order := []string{"apkd -download", "\n  -download link", "\n  -dir directory", "\n  -v\n",
		"\n  -abi abi", "\n  -sdk level", "\n  -dpi density", "\n  -vc code",
		"\n  -addr", "APKD_ADDR", "\n  -sessions", "\n  -version\n"}
	last := -1
	for _, s := range order {
		i := strings.Index(usage, s)
		if i < 0 {
			t.Fatalf("usage lacks %q:\n%s", s, usage)
		}
		if i < last {
			t.Fatalf("%q appears out of order:\n%s", s, usage)
		}
		last = i
	}
	for _, s := range []string{"arm64-v8a", "xxxhdpi", "21-40", "(default \"127.0.0.1:8080\")"} {
		if !strings.Contains(usage, s) {
			t.Errorf("usage lacks %q:\n%s", s, usage)
		}
	}
}
