// SPDX-License-Identifier: GPL-3.0-or-later

package gplay

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ryptozee/apkd/internal/playpb"
)

var update = flag.Bool("update", false, "rewrite golden fixtures in testdata/fixtures")

const fixtureDir = "../../testdata/fixtures"

// Hashes as Play sends them: base64 of the raw digest. The base one uses the
// URL-safe alphabet without padding, the split one standard with padding.
const (
	baseSHA256Hex  = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
	baseSHA256B64  = "n4bQgYhMfWWaL-qgxVrQFaO_TxsrC4Is0V1sFbDwCgg"
	splitSHA256Hex = "ad1a64057f9ab34fecfe3f4ee78660bb0316dbda9370581ffbeb1e8bddf3d598"
	splitSHA256B64 = "rRpkBX+as0/s/j9O54ZguwMW29qTcFgf++sei93z1Zg="
)

// itemsFixture is a getItems answer for com.example.app: free, version 42.
func itemsFixture() *playpb.ItemResponse {
	text := func(s string) *playpb.ItemResponse_Text { return &playpb.ItemResponse_Text{Data: s} }
	return &playpb.ItemResponse{Item: []*playpb.ItemResponse_Item{{
		Metadata: &playpb.ItemResponse_MetadataWrapper{
			PackageName: text("com.example.app"),
			RegionalMetadata: &playpb.ItemResponse_RegionalMetadata{
				AppName: text("Example App"),
				Price: &playpb.ItemResponse_Price{OfferWrapper: &playpb.ItemResponse_OfferWrapper{
					Offer: []*playpb.ItemResponse_Offer{{Amount: &playpb.ItemResponse_Amount{
						Money: &playpb.ItemResponse_Money{Micros: 0, FormattedAmount: "Free"},
					}}},
				}},
			},
			GenericMetadata: &playpb.ItemResponse_GenericMetadata{
				VersionInfo:   &playpb.ItemResponse_VersionInfo{VersionCode: 42, VersionString: "4.2.0", OfferType: 1},
				DeveloperTag:  &playpb.ItemResponse_Tag{Name: "Example Developer"},
				DeveloperName: text("Google Commerce Ltd"),
			},
		},
	}}}
}

// deliveryFixture is a delivery answer for com.example.app 42: base, two
// config splits, a main and a patch OBB, and one download cookie.
func deliveryFixture() *playpb.PlayResponse {
	return &playpb.PlayResponse{Payload: &playpb.PlayPayload{DeliveryResponse: &playpb.DeliveryResponse{
		Status: 1,
		AppDelivery: &playpb.AppDelivery{
			DownloadSize: 1000,
			DownloadUrl:  "https://play.googleapis.com/download/by-token/download?token=base",
			Sha256Hash:   baseSHA256B64,
			Sha1:         "irrelevant",
			SplitDelivery: []*playpb.SplitDelivery{
				{Name: "config.arm64_v8a", DownloadSize: 200, DownloadUrl: "https://play.googleapis.com/download/by-token/download?token=abi", Sha256: splitSHA256B64},
				{Name: "config.xxhdpi", DownloadSize: 30, DownloadUrl: "https://play.googleapis.com/download/by-token/download?token=dpi"},
			},
			ExtraFiles: []*playpb.FileMetadata{
				{FileType: 0, Size: 5000, DownloadUrl: "https://play.googleapis.com/download/by-token/download?token=main"},
				{FileType: 1, VersionCode: 40, Size: 700, DownloadUrl: "https://play.googleapis.com/download/by-token/download?token=patch"},
			},
			Cookies:           []*playpb.HttpCookie{{Name: "AuthCookie", Value: "secret-cookie"}},
			ServedVersionCode: 42,
		},
	}}}
}

var fixtures = map[string]func() proto.Message{
	"getitems_com.example.app.pb":    func() proto.Message { return itemsFixture() },
	"delivery_com.example.app_42.pb": func() proto.Message { return deliveryFixture() },
}

func marshalDeterministic(t *testing.T, m proto.Message) []byte {
	t.Helper()
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// loadFixture returns golden bytes from testdata/fixtures.
func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixtureDir, name))
	if err != nil {
		t.Fatalf("%v (run go test ./internal/gplay -run TestGoldenFixtures -update)", err)
	}
	return b
}

func TestGoldenFixtures(t *testing.T) {
	for name, build := range fixtures {
		want := marshalDeterministic(t, build())
		path := filepath.Join(fixtureDir, name)
		if *update {
			if err := os.WriteFile(path, want, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		got := loadFixture(t, name)
		if !bytes.Equal(got, want) {
			t.Errorf("%s is stale; rerun with -update", name)
		}
	}
}
