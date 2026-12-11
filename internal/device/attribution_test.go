// SPDX-License-Identifier: GPL-3.0-or-later

package device

import (
	"strings"
	"testing"
)

// The embedded profiles are copied from gplayapi and must say so in their
// comment header, which the parser must skip.
func TestEmbeddedProfilesCarryAttribution(t *testing.T) {
	holders := map[string]string{
		"px_9a":              "2023 The Calyx Institute",
		"google_kiwi_x86_64": "2024 The Calyx Institute",
	}
	for name, holder := range holders {
		raw, err := profileFS.ReadFile("profiles/" + name + ".properties")
		if err != nil {
			t.Fatal(err)
		}
		var header []string
		entries := 0
		for _, line := range strings.Split(string(raw), "\n") {
			switch {
			case strings.HasPrefix(line, "#"):
				header = append(header, line)
			case strings.TrimSpace(line) != "":
				entries++
			}
		}
		text := strings.Join(header, "\n")
		for _, want := range []string{
			"# SPDX-License-Identifier: GPL-3.0-or-later",
			"# SPDX-FileCopyrightText: " + holder,
			"gplayapi (Aurora OSS)",
			"lib/src/main/resources/com/aurora/gplayapi/device/" + name + ".properties",
			"commit d6e46f0",
			"unmodified",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: header lacks %q", name, want)
			}
		}

		p, _ := Lookup(name)
		if len(p.Props) != entries {
			t.Errorf("%s: %d properties parsed from %d entry lines", name, len(p.Props), entries)
		}
		for k := range p.Props {
			if strings.Contains(k, "SPDX") || strings.HasPrefix(k, "#") {
				t.Errorf("%s: comment parsed as key %q", name, k)
			}
		}
	}
}
