// SPDX-License-Identifier: GPL-3.0-or-later

// Package options parses and validates the device-targeting options shared
// by the CLI flags (-abi, -sdk, -dpi, -vc) and the HTTP API's query
// parameters (abi, sdk, dpi, vc), so both accept exactly the same values and
// report the same errors.
package options

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/ryptozee/apkd/internal/apk"
	"github.com/ryptozee/apkd/internal/device"
)

// ABIs are the accepted native ABIs, in the order they are listed in help
// and error text.
var ABIs = []string{"arm64-v8a", "armeabi-v7a", "x86", "x86_64"}

// Densities are the accepted screen density buckets, lowest first.
var Densities = []string{"ldpi", "mdpi", "tvdpi", "hdpi", "xhdpi", "xxhdpi", "xxxhdpi"}

// MinSDK and MaxSDK bound the accepted Android API level.
const MinSDK, MaxSDK = 21, 40

// Error is an invalid option. Field is the option's name (abi, sdk, dpi or
// vc); the message starts with it, e.g. "sdk: must be an integer 21-40".
type Error struct {
	Field string
	Msg   string
}

func (e *Error) Error() string { return e.Field + ": " + e.Msg }

// Parse validates raw option values. An empty string leaves that option
// unset (the device profile's own value, or the latest version).
func Parse(abi, sdk, dpi, vc string) (apk.Options, error) {
	var opt apk.Options
	if abi != "" {
		if !contains(ABIs, abi) {
			return apk.Options{}, &Error{"abi", "must be one of " + strings.Join(ABIs, ", ")}
		}
		opt.ABI = abi
	}
	if sdk != "" {
		n, err := strconv.Atoi(sdk)
		if err != nil || n < MinSDK || n > MaxSDK {
			return apk.Options{}, &Error{"sdk", fmt.Sprintf("must be an integer %d-%d", MinSDK, MaxSDK)}
		}
		opt.SDK = n
	}
	if dpi != "" {
		if !contains(Densities, dpi) {
			return apk.Options{}, &Error{"dpi", "must be one of " + strings.Join(Densities, ", ")}
		}
		opt.DPI = dpi
	}
	if vc != "" {
		n, err := strconv.Atoi(vc)
		if err != nil || n < 1 {
			return apk.Options{}, &Error{"vc", "must be a positive version code"}
		}
		opt.VersionCode = n
	}
	return opt, nil
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// Device describes the device profile Google Play is shown for a set of
// options. It is part of the download manifest and of /api/info.
type Device struct {
	Profile string   `json:"profile"` // embedded profile name, e.g. "px_9a"
	ABI     []string `json:"abi"`     // native platforms, preferred first
	SDK     int      `json:"sdk"`     // Android API level
	Density int      `json:"density"` // screen density in dpi
}

// Target returns the device the Google Play client presents for opt: the
// default profile targeted with opt, as the resolver itself builds it.
func Target(opt apk.Options) (Device, error) {
	p, err := device.Default().With(opt)
	if err != nil {
		return Device{}, err
	}
	d := Device{Profile: p.Name}
	for _, s := range strings.Split(p.Props["Platforms"], ",") {
		if s = strings.TrimSpace(s); s != "" {
			d.ABI = append(d.ABI, s)
		}
	}
	d.SDK, _ = strconv.Atoi(strings.TrimSpace(p.Props["Build.VERSION.SDK_INT"]))
	d.Density, _ = strconv.Atoi(strings.TrimSpace(p.Props["Screen.Density"]))
	return d, nil
}
