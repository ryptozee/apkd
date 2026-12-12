// SPDX-License-Identifier: GPL-3.0-or-later

package options

import (
	"errors"
	"reflect"
	"testing"

	"github.com/ryptozee/apkd/internal/apk"
)

func TestParseValid(t *testing.T) {
	got, err := Parse("armeabi-v7a", "30", "xxhdpi", "7")
	if err != nil {
		t.Fatal(err)
	}
	want := apk.Options{ABI: "armeabi-v7a", SDK: 30, DPI: "xxhdpi", VersionCode: 7}
	if got != want {
		t.Fatalf("Parse = %+v, want %+v", got, want)
	}
	if got, err := Parse("", "", "", ""); err != nil || got != (apk.Options{}) {
		t.Fatalf("empty input = %+v, %v; want zero options", got, err)
	}
	for _, abi := range ABIs {
		if _, err := Parse(abi, "", "", ""); err != nil {
			t.Errorf("abi %q: %v", abi, err)
		}
	}
	for _, dpi := range Densities {
		if _, err := Parse("", "", dpi, ""); err != nil {
			t.Errorf("dpi %q: %v", dpi, err)
		}
	}
	for _, sdk := range []string{"21", "40"} {
		if _, err := Parse("", sdk, "", ""); err != nil {
			t.Errorf("sdk %s: %v", sdk, err)
		}
	}
}

func TestParseErrors(t *testing.T) {
	cases := []struct {
		abi, sdk, dpi, vc string
		field, msg        string
	}{
		{abi: "mips", field: "abi", msg: "abi: must be one of arm64-v8a, armeabi-v7a, x86, x86_64"},
		{sdk: "20", field: "sdk", msg: "sdk: must be an integer 21-40"},
		{sdk: "41", field: "sdk", msg: "sdk: must be an integer 21-40"},
		{sdk: "thirty", field: "sdk", msg: "sdk: must be an integer 21-40"},
		{dpi: "huge", field: "dpi", msg: "dpi: must be one of ldpi, mdpi, tvdpi, hdpi, xhdpi, xxhdpi, xxxhdpi"},
		{vc: "0", field: "vc", msg: "vc: must be a positive version code"},
		{vc: "-3", field: "vc", msg: "vc: must be a positive version code"},
		{vc: "x", field: "vc", msg: "vc: must be a positive version code"},
	}
	for _, tc := range cases {
		_, err := Parse(tc.abi, tc.sdk, tc.dpi, tc.vc)
		var e *Error
		if !errors.As(err, &e) {
			t.Fatalf("%+v: err = %v, want *Error", tc, err)
		}
		if e.Field != tc.field || err.Error() != tc.msg {
			t.Errorf("%+v: got field %q, %q", tc, e.Field, err.Error())
		}
	}
}

func TestTargetDescribesTheDeviceProfile(t *testing.T) {
	d, err := Target(apk.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if d.Profile == "" || len(d.ABI) == 0 || d.SDK == 0 || d.Density == 0 {
		t.Fatalf("default device incomplete: %+v", d)
	}
	d, err = Target(apk.Options{ABI: "armeabi-v7a", SDK: 30, DPI: "xxhdpi"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(d.ABI, []string{"armeabi-v7a", "armeabi"}) || d.SDK != 30 || d.Density != 480 {
		t.Fatalf("targeted device = %+v", d)
	}
	x86, err := Target(apk.Options{ABI: "x86_64"})
	if err != nil {
		t.Fatal(err)
	}
	if x86.Profile != d.Profile || !reflect.DeepEqual(x86.ABI, []string{"x86_64", "x86"}) {
		t.Fatalf("x86_64 should keep the same phone with an x86 ABI list: %+v", x86)
	}
}
