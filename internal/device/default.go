// SPDX-License-Identifier: GPL-3.0-or-later

package device

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/ryptozee/apkd/internal/apk"
)

//go:embed profiles/*.properties
var profileFS embed.FS

const (
	defaultName = "px_9a"              // recent 64-bit-only arm64 phone
	x86Name     = "google_kiwi_x86_64" // Play Games on PC: x86_64 + x86
)

// requiredKeys are the properties check-in and request signing need.
var requiredKeys = []string{
	"Build.HARDWARE", "Build.RADIO", "Build.BOOTLOADER", "Build.FINGERPRINT",
	"Build.ID", "Build.BRAND", "Build.DEVICE", "Build.VERSION.SDK_INT",
	"Build.VERSION.RELEASE", "Build.MODEL", "Build.MANUFACTURER", "Build.PRODUCT",
	"Platforms", "Screen.Density", "Vending.version", "Vending.versionString",
	"GSF.version", "Client",
}

var embedded = loadEmbedded()

func loadEmbedded() map[string]Profile {
	entries, err := profileFS.ReadDir("profiles")
	if err != nil {
		panic(err)
	}
	out := map[string]Profile{}
	for _, e := range entries {
		data, err := profileFS.ReadFile("profiles/" + e.Name())
		if err != nil {
			panic(err)
		}
		props, err := ParseProperties(bytes.NewReader(data))
		if err != nil {
			panic(fmt.Sprintf("device: embedded profile %s: %v", e.Name(), err))
		}
		name := strings.TrimSuffix(e.Name(), ".properties")
		out[name] = Profile{Name: name, Props: props}
	}
	return out
}

// Lookup returns a copy of the embedded profile with the given name.
func Lookup(name string) (Profile, bool) {
	p, ok := embedded[name]
	if !ok {
		return Profile{}, false
	}
	return p.clone(), true
}

// Default returns a fresh copy of the default profile (Google Pixel 9a,
// arm64-v8a, Android 15).
func Default() Profile {
	p, _ := Lookup(defaultName)
	return p
}

func (p Profile) clone() Profile {
	return Profile{Name: p.Name, Props: maps.Clone(p.Props)}
}

// ErrUnsupported marks device options that no real device could have.
var ErrUnsupported = errors.New("device: unsupported targeting")

// Densities maps Android density buckets to their dpi value.
var Densities = map[string]int{
	"ldpi": 120, "mdpi": 160, "tvdpi": 213, "hdpi": 240,
	"xhdpi": 320, "xxhdpi": 480, "xxxhdpi": 640,
}

// abiPlatforms is the native ABI list presented for each requested ABI.
// armeabi-v7a and x86 present 32-bit only, so Play cannot serve 64-bit code.
var abiPlatforms = map[string]string{
	"arm64-v8a":   "arm64-v8a",
	"armeabi-v7a": "armeabi-v7a,armeabi",
	"x86_64":      "x86_64,x86",
	"x86":         "x86",
}

const maxSDK = 40

// With returns a copy of p targeted at opt: ABI (the native platform list;
// an x86 ABI on an ARM device switches to the embedded x86_64 device, and an
// ARM ABI on an x86 device back to the default device), SDK level and screen
// density. Zero values keep the profile's own. Impossible combinations
// return an error wrapping ErrUnsupported.
func (p Profile) With(opt apk.Options) (Profile, error) {
	if opt.VersionCode < 0 {
		return Profile{}, fmt.Errorf("%w: negative version code", ErrUnsupported)
	}
	out := p.clone()

	if opt.ABI != "" {
		platforms, ok := abiPlatforms[opt.ABI]
		if !ok {
			return Profile{}, fmt.Errorf("%w: unknown ABI %q", ErrUnsupported, opt.ABI)
		}
		if family(opt.ABI) != family(firstPlatform(out)) {
			base := defaultName
			if family(opt.ABI) == "x86" {
				base = x86Name
			}
			out, _ = Lookup(base)
		}
		out.Props["Platforms"] = platforms
	}

	if opt.SDK != 0 {
		if opt.SDK < 1 || opt.SDK > maxSDK {
			return Profile{}, fmt.Errorf("%w: SDK %d out of range", ErrUnsupported, opt.SDK)
		}
		out.Props["Build.VERSION.SDK_INT"] = strconv.Itoa(opt.SDK)
		if rel := releaseFor(opt.SDK); rel != "" {
			out.Props["Build.VERSION.RELEASE"] = rel
		}
	}

	if opt.DPI != "" {
		d, ok := Densities[opt.DPI]
		if !ok {
			return Profile{}, fmt.Errorf("%w: unknown density %q", ErrUnsupported, opt.DPI)
		}
		out.Props["Screen.Density"] = strconv.Itoa(d)
	}

	sdk, _ := strconv.Atoi(out.Props["Build.VERSION.SDK_INT"])
	for _, abi := range out.list("Platforms") {
		if (abi == "arm64-v8a" || abi == "x86_64") && sdk < 21 {
			return Profile{}, fmt.Errorf("%w: %s needs SDK 21 or later, got %d", ErrUnsupported, abi, sdk)
		}
	}
	return out, nil
}

func firstPlatform(p Profile) string {
	if l := p.list("Platforms"); len(l) > 0 {
		return l[0]
	}
	return ""
}

func family(abi string) string {
	if strings.HasPrefix(abi, "x86") {
		return "x86"
	}
	return "arm"
}

// releaseFor maps an API level to its Android release string.
func releaseFor(sdk int) string {
	known := map[int]string{
		14: "4.0", 15: "4.0.3", 16: "4.1", 17: "4.2", 18: "4.3", 19: "4.4", 20: "4.4W",
		21: "5.0", 22: "5.1", 23: "6.0", 24: "7.0", 25: "7.1", 26: "8.0", 27: "8.1",
		28: "9", 29: "10", 30: "11", 31: "12", 32: "12", 33: "13", 34: "14", 35: "15",
	}
	if r, ok := known[sdk]; ok {
		return r
	}
	if sdk >= 36 {
		return strconv.Itoa(sdk - 20) // 36 → 16, and so on
	}
	return ""
}

// list splits a comma-separated property, dropping empty elements.
func (p Profile) list(key string) []string {
	var out []string
	for _, s := range strings.Split(p.Props[key], ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (p Profile) str(key string) string { return p.Props[key] }

func (p Profile) int(key string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(p.Props[key]))
	return n
}
