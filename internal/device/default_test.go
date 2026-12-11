// SPDX-License-Identifier: GPL-3.0-or-later

package device

import (
	"errors"
	"testing"

	"github.com/ryptozee/apkd/internal/apk"
)

func TestDefaultIsPixel9a(t *testing.T) {
	p := Default()
	if p.Name != "px_9a" {
		t.Fatalf("Name = %q", p.Name)
	}
	checks := map[string]string{
		"Build.MODEL":           "Pixel 9a",
		"Build.VERSION.SDK_INT": "35",
		"Platforms":             "arm64-v8a",
		"Screen.Density":        "420",
		"Build.FINGERPRINT":     "google/tegu/tegu:15/BD4A.250405.003/13238919:user/release-keys",
	}
	for k, want := range checks {
		if got := p.Props[k]; got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

func TestDefaultReturnsAFreshCopy(t *testing.T) {
	a := Default()
	a.Props["Build.MODEL"] = "tampered"
	if Default().Props["Build.MODEL"] != "Pixel 9a" {
		t.Fatal("mutating one Default() leaked into the next")
	}
}

func TestEmbeddedProfilesAreComplete(t *testing.T) {
	for _, name := range []string{"px_9a", "google_kiwi_x86_64"} {
		p, ok := Lookup(name)
		if !ok {
			t.Fatalf("profile %s not embedded", name)
		}
		for _, k := range requiredKeys {
			if p.Props[k] == "" {
				t.Errorf("%s: missing %s", name, k)
			}
		}
	}
	if _, ok := Lookup("nope"); ok {
		t.Fatal("Lookup of unknown profile succeeded")
	}
}

func TestWith(t *testing.T) {
	tests := []struct {
		name      string
		opt       apk.Options
		profile   string
		platforms string
		sdk       string
		release   string
		density   string
	}{
		{"defaults", apk.Options{}, "px_9a", "arm64-v8a", "35", "15", "420"},
		{"arm64", apk.Options{ABI: "arm64-v8a"}, "px_9a", "arm64-v8a", "35", "15", "420"},
		{"armv7 is 32-bit only", apk.Options{ABI: "armeabi-v7a"}, "px_9a", "armeabi-v7a,armeabi", "35", "15", "420"},
		{"x86_64 switches device", apk.Options{ABI: "x86_64"}, "google_kiwi_x86_64", "x86_64,x86", "34", "14", "240"},
		{"x86 is 32-bit only", apk.Options{ABI: "x86"}, "google_kiwi_x86_64", "x86", "34", "14", "240"},
		{"sdk", apk.Options{SDK: 30}, "px_9a", "arm64-v8a", "30", "11", "420"},
		{"sdk 33", apk.Options{SDK: 33}, "px_9a", "arm64-v8a", "33", "13", "420"},
		{"ldpi", apk.Options{DPI: "ldpi"}, "px_9a", "arm64-v8a", "35", "15", "120"},
		{"mdpi", apk.Options{DPI: "mdpi"}, "px_9a", "arm64-v8a", "35", "15", "160"},
		{"tvdpi", apk.Options{DPI: "tvdpi"}, "px_9a", "arm64-v8a", "35", "15", "213"},
		{"hdpi", apk.Options{DPI: "hdpi"}, "px_9a", "arm64-v8a", "35", "15", "240"},
		{"xhdpi", apk.Options{DPI: "xhdpi"}, "px_9a", "arm64-v8a", "35", "15", "320"},
		{"xxhdpi", apk.Options{DPI: "xxhdpi"}, "px_9a", "arm64-v8a", "35", "15", "480"},
		{"xxxhdpi", apk.Options{DPI: "xxxhdpi"}, "px_9a", "arm64-v8a", "35", "15", "640"},
		{"armv7 old sdk", apk.Options{ABI: "armeabi-v7a", SDK: 19}, "px_9a", "armeabi-v7a,armeabi", "19", "4.4", "420"},
		{"x86 old sdk", apk.Options{ABI: "x86", SDK: 19}, "google_kiwi_x86_64", "x86", "19", "4.4", "240"},
		{"future sdk", apk.Options{SDK: 38}, "px_9a", "arm64-v8a", "38", "18", "420"},
		{"all", apk.Options{ABI: "x86_64", SDK: 29, DPI: "xxhdpi", VersionCode: 5}, "google_kiwi_x86_64", "x86_64,x86", "29", "10", "480"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := Default().With(tt.opt)
			if err != nil {
				t.Fatal(err)
			}
			if p.Name != tt.profile {
				t.Errorf("Name = %q, want %q", p.Name, tt.profile)
			}
			for k, want := range map[string]string{
				"Platforms":             tt.platforms,
				"Build.VERSION.SDK_INT": tt.sdk,
				"Build.VERSION.RELEASE": tt.release,
				"Screen.Density":        tt.density,
			} {
				if got := p.Props[k]; got != want {
					t.Errorf("%s = %q, want %q", k, got, want)
				}
			}
		})
	}
}

func TestWithDoesNotMutateReceiver(t *testing.T) {
	base := Default()
	if _, err := base.With(apk.Options{ABI: "armeabi-v7a", SDK: 30, DPI: "mdpi"}); err != nil {
		t.Fatal(err)
	}
	if base.Props["Platforms"] != "arm64-v8a" || base.Props["Build.VERSION.SDK_INT"] != "35" || base.Props["Screen.Density"] != "420" {
		t.Fatalf("receiver mutated: %v %v %v", base.Props["Platforms"], base.Props["Build.VERSION.SDK_INT"], base.Props["Screen.Density"])
	}
}

func TestWithTargetingChangesKey(t *testing.T) {
	keys := map[string]bool{}
	for _, opt := range []apk.Options{{}, {ABI: "armeabi-v7a"}, {ABI: "x86_64"}, {SDK: 30}, {DPI: "mdpi"}} {
		p, err := Default().With(opt)
		if err != nil {
			t.Fatal(err)
		}
		keys[p.Key()] = true
	}
	if len(keys) != 5 {
		t.Fatalf("expected 5 distinct keys, got %d", len(keys))
	}
	a, _ := Default().With(apk.Options{VersionCode: 1})
	b, _ := Default().With(apk.Options{VersionCode: 2})
	if a.Key() != b.Key() {
		t.Fatal("VersionCode must not affect the device key")
	}
}

func TestWithRejectsImpossibleCombinations(t *testing.T) {
	for name, opt := range map[string]apk.Options{
		"unknown abi":           {ABI: "mips"},
		"unknown dpi":           {DPI: "huge"},
		"negative sdk":          {SDK: -1},
		"sdk too high":          {SDK: 99},
		"arm64 before api 21":   {ABI: "arm64-v8a", SDK: 19},
		"default before api 21": {SDK: 20},
		"x86_64 before api 21":  {ABI: "x86_64", SDK: 20},
		"negative version code": {VersionCode: -1},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Default().With(opt)
			if err == nil {
				t.Fatal("expected an error")
			}
			if !errors.Is(err, ErrUnsupported) {
				t.Fatalf("error %v does not wrap ErrUnsupported", err)
			}
		})
	}
}
