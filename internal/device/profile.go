// SPDX-License-Identifier: GPL-3.0-or-later

// Package device holds Android device profiles: the Build/config properties
// APKd presents to Google Play at check-in. Play uses them to pick the config
// splits (ABI, screen density, SDK) it delivers.
//
// Profile and Key are shared with the session pool (internal/auth), which
// keys sessions by Profile.Key.
package device

// Profile is a device identity, as a Java-style .properties map
// (keys like Build.FINGERPRINT, Platforms, Screen.Density, Build.VERSION.SDK_INT).
type Profile struct {
	Name  string            // e.g. "px_9a"
	Props map[string]string // raw properties
}

// Key identifies a profile's Play targeting. Sessions are bound to the device
// that checked in, so the session pool caches one session set per Key.
func (p Profile) Key() string {
	return p.Name + "|" + p.Props["Platforms"] + "|" + p.Props["Build.VERSION.SDK_INT"] + "|" + p.Props["Screen.Density"]
}
