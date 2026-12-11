// SPDX-License-Identifier: GPL-3.0-or-later

package device

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ryptozee/apkd/internal/playpb"
)

func testProfile() Profile {
	return Profile{Name: "t", Props: map[string]string{
		"Build.FINGERPRINT":     "brand/prod/dev:15/ID1/1:user/release-keys",
		"Build.HARDWARE":        "hw",
		"Build.BRAND":           "brand",
		"Build.RADIO":           "radio",
		"Build.BOOTLOADER":      "boot",
		"Build.DEVICE":          "dev",
		"Build.VERSION.SDK_INT": "35",
		"Build.VERSION.RELEASE": "15",
		"Build.MODEL":           "Model X",
		"Build.MANUFACTURER":    "Maker",
		"Build.PRODUCT":         "prod",
		"Build.ID":              "ID1",
		"Client":                "android-google",
		"GSF.version":           "251333035",
		"CellOperator":          "310",
		"SimOperator":           "38",
		"Roaming":               "mobile-notroaming",
		"TimeZone":              "UTC-10",
		"Vending.version":       "84582130",
		"Vending.versionString": "45.8.21-31 [0] [PR] 747433787",
		"Platforms":             "arm64-v8a,armeabi-v7a",
		"TouchScreen":           "3",
		"Keyboard":              "1",
		"Navigation":            "1",
		"ScreenLayout":          "2",
		"HasHardKeyboard":       "false",
		"HasFiveWayNavigation":  "true",
		"Screen.Density":        "420",
		"Screen.Width":          "1080",
		"Screen.Height":         "2424",
		"SharedLibraries":       "lib.a,lib.b",
		"Features":              "feat.a,feat.b",
		"Locales":               "en,en_US",
		"GL.Version":            "196610",
		"GL.Extensions":         ",GL_a,GL_b",
	}}
}

func TestUserAgents(t *testing.T) {
	p := testProfile()
	if got, want := p.PlayUserAgent(), "Android-Finsky/45.8.21-31 [0] [PR] 747433787 (api=3,versionCode=84582130,sdk=35,device=dev,hardware=hw,product=prod,platformVersionRelease=15,model=Model X,buildId=ID1,isWideScreen=0,supportedAbis=arm64-v8a;armeabi-v7a)"; got != want {
		t.Errorf("PlayUserAgent\n got %q\nwant %q", got, want)
	}
	if got, want := p.DalvikUserAgent(), "Dalvik/2.1.0 (Linux; U; Android 35; brand Model X Build/ID1)"; got != want {
		t.Errorf("DalvikUserAgent\n got %q\nwant %q", got, want)
	}
	if got, want := p.AuthUserAgent(), "GoogleAuth/1.4 (dev ID1)"; got != want {
		t.Errorf("AuthUserAgent\n got %q\nwant %q", got, want)
	}
}

func TestDeviceConfig(t *testing.T) {
	got := testProfile().DeviceConfig()
	feat := func(n string) *playpb.DeviceFeature {
		return &playpb.DeviceFeature{Name: proto.String(n), Value: proto.Int32(0)}
	}
	want := &playpb.DeviceConfigurationProto{
		TouchScreen:            proto.Int32(3),
		Keyboard:               proto.Int32(1),
		Navigation:             proto.Int32(1),
		ScreenLayout:           proto.Int32(2),
		HasHardKeyboard:        proto.Bool(false),
		HasFiveWayNavigation:   proto.Bool(true),
		LowRamDevice:           proto.Int32(0),
		MaxNumOfCpuCores:       proto.Int32(8),
		TotalMemoryBytes:       proto.Int64(8589935000),
		DeviceClass:            proto.Int32(0),
		ScreenDensity:          proto.Int32(420),
		ScreenWidth:            proto.Int32(1080),
		ScreenHeight:           proto.Int32(2424),
		NativePlatform:         []string{"arm64-v8a", "armeabi-v7a"},
		SystemSharedLibrary:    []string{"lib.a", "lib.b"},
		SystemAvailableFeature: []string{"feat.a", "feat.b"},
		SystemSupportedLocale:  []string{"en", "en_US"},
		GlEsVersion:            proto.Int32(196610),
		GlExtension:            []string{"GL_a", "GL_b"},
		DeviceFeature:          []*playpb.DeviceFeature{feat("feat.a"), feat("feat.b")},
	}
	if !proto.Equal(got, want) {
		t.Fatalf("DeviceConfig\n got %v\nwant %v", got, want)
	}
}

func TestCheckinRequest(t *testing.T) {
	p := testProfile()
	now := time.Unix(1765000000, 0)
	got := p.CheckinRequest("en-US", now)
	want := &playpb.AndroidCheckinRequest{
		Id: proto.Int64(0),
		Checkin: &playpb.AndroidCheckinProto{
			Build: &playpb.AndroidBuildProto{
				Id:             proto.String("brand/prod/dev:15/ID1/1:user/release-keys"),
				Product:        proto.String("hw"),
				Carrier:        proto.String("brand"),
				Radio:          proto.String("radio"),
				Bootloader:     proto.String("boot"),
				Device:         proto.String("dev"),
				SdkVersion:     proto.Int32(35),
				Model:          proto.String("Model X"),
				Manufacturer:   proto.String("Maker"),
				BuildProduct:   proto.String("prod"),
				Client:         proto.String("android-google"),
				OtaInstalled:   proto.Bool(false),
				Timestamp:      proto.Int64(1765000000),
				GoogleServices: proto.Int32(251333035),
			},
			LastCheckinMsec: proto.Int64(0),
			CellOperator:    proto.String("310"),
			SimOperator:     proto.String("38"),
			Roaming:         proto.String("mobile-notroaming"),
			UserNumber:      proto.Int32(0),
		},
		Locale:              proto.String("en_US"),
		TimeZone:            proto.String("UTC-10"),
		Version:             proto.Int32(3),
		DeviceConfiguration: p.DeviceConfig(),
		Fragment:            proto.Int32(0),
	}
	if !proto.Equal(got, want) {
		t.Fatalf("CheckinRequest\n got %v\nwant %v", got, want)
	}
}

func TestJavaLocale(t *testing.T) {
	for in, want := range map[string]string{
		"en-US":  "en_US",
		"en":     "en",
		"de_DE":  "de_DE",
		"es-419": "es_419",
		"":       "en_US",
	} {
		if got := javaLocale(in); got != want {
			t.Errorf("javaLocale(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDefaultProfileBuildsWireMessages(t *testing.T) {
	p := Default()
	req := p.CheckinRequest("en-US", time.Unix(1, 0))
	if _, err := proto.Marshal(req); err != nil {
		t.Fatal(err)
	}
	if req.GetCheckin().GetBuild().GetSdkVersion() != 35 {
		t.Fatalf("sdk = %d", req.GetCheckin().GetBuild().GetSdkVersion())
	}
	if n := len(req.GetDeviceConfiguration().GetSystemAvailableFeature()); n < 10 {
		t.Fatalf("only %d features", n)
	}
}
