// SPDX-License-Identifier: GPL-3.0-or-later

package device

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseProperties(t *testing.T) {
	in := strings.Join([]string{
		"# a comment",
		"! another comment",
		"",
		"Build.FINGERPRINT=google/tegu/tegu\\:15/BD4A.250405.003/13238919\\:user/release-keys",
		"  Build.MODEL = Pixel 9a",
		"Colon.Sep: value",
		"Empty=",
		"Multi=one,\\",
		"    two,\\",
		"    three",
		"Escapes=tab\\there\\nnl\\\\back\\=eq",
		"Spaced\\ Key=v",
	}, "\n")

	got, err := ParseProperties(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"Build.FINGERPRINT": "google/tegu/tegu:15/BD4A.250405.003/13238919:user/release-keys",
		"Build.MODEL":       "Pixel 9a",
		"Colon.Sep":         "value",
		"Empty":             "",
		"Multi":             "one,two,three",
		"Escapes":           "tab\there\nnl\\back=eq",
		"Spaced Key":        "v",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %#v\nwant %#v", got, want)
	}
}

func TestParsePropertiesHandlesCRLF(t *testing.T) {
	got, err := ParseProperties(strings.NewReader("A=1\r\nB=2\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got["A"] != "1" || got["B"] != "2" {
		t.Fatalf("got %#v", got)
	}
}

func TestListSplitsAndDropsEmpty(t *testing.T) {
	p := Profile{Props: map[string]string{"L": ",a,,b,", "E": ""}}
	if got := p.list("L"); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("list = %q", got)
	}
	if got := p.list("E"); len(got) != 0 {
		t.Fatalf("empty list = %q", got)
	}
	if got := p.list("missing"); len(got) != 0 {
		t.Fatalf("missing list = %q", got)
	}
}
