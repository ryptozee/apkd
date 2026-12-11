// SPDX-License-Identifier: GPL-3.0-or-later

package main

import "runtime/debug"

// version is set at link time for releases:
//
//	go build -ldflags "-X main.version=v1.2.3" ./cmd/apkd
//
// When empty, the module version from the build info is used, so
// `go install github.com/ryptozee/apkd/cmd/apkd@v0.1.0` reports v0.1.0.
var version string

// buildVersion is the version apkd reports with -version and in manifests.
func buildVersion() string {
	bi, ok := debug.ReadBuildInfo()
	return versionString(version, bi, ok)
}

// versionString picks, in order: the -ldflags version; the main module's
// version (a release tag from `go install ...@vX`, or the pseudo-version
// `go build` stamps from git, which already names the commit); otherwise
// "dev", plus the VCS revision when known (dev+<12 hex>[.dirty]).
func versionString(ldflag string, bi *debug.BuildInfo, ok bool) string {
	if ldflag != "" {
		return ldflag
	}
	if !ok || bi == nil {
		return "dev"
	}
	if v := bi.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	var rev string
	var dirty bool
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return "dev"
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	v := "dev+" + rev
	if dirty {
		v += ".dirty"
	}
	return v
}
