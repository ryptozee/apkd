// SPDX-License-Identifier: GPL-3.0-or-later

package device

import "testing"

func TestKeyIdentifiesTargeting(t *testing.T) {
	base := Profile{Name: "px_9a", Props: map[string]string{
		"Platforms":             "arm64-v8a,armeabi-v7a,armeabi",
		"Build.VERSION.SDK_INT": "35",
		"Screen.Density":        "420",
		"Build.MODEL":           "Pixel 9a",
	}}
	clone := func(k, v string) Profile {
		p := Profile{Name: base.Name, Props: map[string]string{}}
		for kk, vv := range base.Props {
			p.Props[kk] = vv
		}
		p.Props[k] = v
		return p
	}

	if base.Key() != clone("Build.MODEL", "Other").Key() {
		t.Fatal("non-targeting props must not change the key")
	}
	for _, k := range []string{"Platforms", "Build.VERSION.SDK_INT", "Screen.Density"} {
		if base.Key() == clone(k, "x").Key() {
			t.Fatalf("changing %s must change the key", k)
		}
	}
	other := base
	other.Name = "sm_s25u"
	if base.Key() == other.Key() {
		t.Fatal("different profile names must have different keys")
	}
}
