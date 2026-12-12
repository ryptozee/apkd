// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ryptozee/apkd/internal/apk"
	"github.com/ryptozee/apkd/internal/apksig"
	"github.com/ryptozee/apkd/internal/apksig/apksigtest"
	"github.com/ryptozee/apkd/internal/options"
)

// saveFiles serves bodies (name -> content, in order) and saves them as one
// release.
func saveFiles(t *testing.T, names []string, bodies map[string]string, types map[string]apk.FileType) *Saved {
	t.Helper()
	paths := map[string]string{}
	for i, n := range names {
		paths["/"+string(rune('a'+i))] = bodies[n]
	}
	srv, _ := cdn(t, paths)
	rel := &apk.Release{Package: "com.a.b", VersionCode: 9}
	for i, n := range names {
		f := file(srv, n, "/"+string(rune('a'+i)), bodies[n], types[n])
		if types[n] == apk.OBB {
			f.SHA256 = ""
		}
		rel.Files = append(rel.Files, f)
	}
	saved, err := Save(context.Background(), srv.Client(), rel, t.TempDir(), SaveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func certOf(s *apksig.Signer) string {
	if s == nil || len(s.Certificates) == 0 {
		return ""
	}
	return s.Certificates[0].SHA256
}

func TestSaveRecordsSignerOfEachAPKInBundle(t *testing.T) {
	c := apksigtest.Cert(t, "Dev")
	names := []string{"base.apk", "split_config.x86_64.apk", "main.9.com.a.b.obb"}
	saved := saveFiles(t, names, map[string]string{
		"base.apk":                string(apksigtest.Signed(t, apksigtest.IDV3, c)),
		"split_config.x86_64.apk": string(apksigtest.Signed(t, apksigtest.IDV2, c)),
		"main.9.com.a.b.obb":      "OBB DATA",
	}, map[string]apk.FileType{"base.apk": apk.Base, "split_config.x86_64.apk": apk.Split, "main.9.com.a.b.obb": apk.OBB})

	if got := certOf(saved.Files[0].Signer); got != apksigtest.Digest(c) || saved.Files[0].Signer.Scheme != "v3" {
		t.Fatalf("base signer = %+v", saved.Files[0].Signer)
	}
	if got := certOf(saved.Files[1].Signer); got != apksigtest.Digest(c) || saved.Files[1].Signer.Scheme != "v2" {
		t.Fatalf("split signer = %+v", saved.Files[1].Signer)
	}
	if saved.Files[2].Signer != nil {
		t.Fatalf("an OBB is not an APK and has no signer: %+v", saved.Files[2].Signer)
	}
	s, err := saved.Signer()
	if err != nil || certOf(s) != apksigtest.Digest(c) {
		t.Fatalf("Signer() = %+v, %v", s, err)
	}
}

func TestSaveRecordsSignerOfSingleAPK(t *testing.T) {
	c := apksigtest.Cert(t, "Dev")
	saved := saveFiles(t, []string{"base.apk"},
		map[string]string{"base.apk": string(apksigtest.Signed(t, apksigtest.IDV2, c))},
		map[string]apk.FileType{"base.apk": apk.Base})
	s, err := saved.Signer()
	if err != nil || certOf(s) != apksigtest.Digest(c) || certOf(saved.Files[0].Signer) != apksigtest.Digest(c) {
		t.Fatalf("Signer() = %+v, %v; file %+v", s, err, saved.Files[0].Signer)
	}
}

func TestSavedSignerMismatch(t *testing.T) {
	a, b := apksigtest.Cert(t, "A"), apksigtest.Cert(t, "B")
	types := map[string]apk.FileType{"base.apk": apk.Base, "split_x.apk": apk.Split}
	for name, split := range map[string]string{
		"other certificate": string(apksigtest.Signed(t, apksigtest.IDV3, b)),
		"unsigned split":    "NOT AN APK",
	} {
		saved := saveFiles(t, []string{"base.apk", "split_x.apk"},
			map[string]string{"base.apk": string(apksigtest.Signed(t, apksigtest.IDV3, a)), "split_x.apk": split}, types)
		if _, err := saved.Signer(); !errors.Is(err, ErrSignerMismatch) {
			t.Errorf("%s: Signer() err = %v, want ErrSignerMismatch", name, err)
		}
	}
}

func TestSaveWithoutSigningBlockHasNoSigner(t *testing.T) {
	saved := saveFiles(t, []string{"base.apk"}, map[string]string{"base.apk": "BASE"},
		map[string]apk.FileType{"base.apk": apk.Base})
	s, err := saved.Signer()
	if s != nil || err != nil || saved.Files[0].Signer != nil {
		t.Fatalf("Signer() = %+v, %v; file %+v (want none, no error)", s, err, saved.Files[0].Signer)
	}
}

func TestManifestRecordsSigner(t *testing.T) {
	c := apksigtest.Cert(t, "Dev")
	saved := saveFiles(t, []string{"base.apk"},
		map[string]string{"base.apk": string(apksigtest.Signed(t, apksigtest.IDV3, c))},
		map[string]apk.FileType{"base.apk": apk.Base})
	rel := &apk.Release{Package: "com.a.b", VersionCode: 9, Files: []apk.File{{Name: "base.apk"}}}
	m := NewManifest(rel, saved, options.Device{}, "v0.2.0", time.Unix(0, 0))

	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		Signer *apksig.Signer `json:"signer"`
		Files  []struct {
			Signer *apksig.Signer `json:"signer"`
		} `json:"files"`
	}
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if certOf(back.Signer) != apksigtest.Digest(c) || back.Signer.Scheme != "v3" ||
		!strings.Contains(back.Signer.Certificates[0].Subject, "CN=Dev") {
		t.Fatalf("manifest signer = %+v", back.Signer)
	}
	if certOf(back.Files[0].Signer) != apksigtest.Digest(c) {
		t.Fatalf("manifest file signer = %+v", back.Files[0].Signer)
	}
}
