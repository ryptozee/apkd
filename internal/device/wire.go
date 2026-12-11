// SPDX-License-Identifier: GPL-3.0-or-later

package device

import (
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ryptozee/apkd/internal/playpb"
)

// PlayUserAgent is the Play Store (Finsky) User-Agent, sent on check-in and
// uploadDeviceConfig.
func (p Profile) PlayUserAgent() string {
	params := []string{
		"api=3",
		"versionCode=" + p.str("Vending.version"),
		"sdk=" + p.str("Build.VERSION.SDK_INT"),
		"device=" + p.str("Build.DEVICE"),
		"hardware=" + p.str("Build.HARDWARE"),
		"product=" + p.str("Build.PRODUCT"),
		"platformVersionRelease=" + p.str("Build.VERSION.RELEASE"),
		"model=" + p.str("Build.MODEL"),
		"buildId=" + p.str("Build.ID"),
		"isWideScreen=0",
		"supportedAbis=" + strings.Join(p.list("Platforms"), ";"),
	}
	return "Android-Finsky/" + p.str("Vending.versionString") + " (" + strings.Join(params, ",") + ")"
}

// DalvikUserAgent is the User-Agent of every anonymous fdfe request
// (getItems, delivery).
func (p Profile) DalvikUserAgent() string {
	return "Dalvik/2.1.0 (Linux; U; Android " + p.str("Build.VERSION.SDK_INT") + "; " +
		p.str("Build.BRAND") + " " + p.str("Build.MODEL") + " Build/" + p.str("Build.ID") + ")"
}

// AuthUserAgent is the GoogleAuth User-Agent of the account lane's /auth.
func (p Profile) AuthUserAgent() string {
	return "GoogleAuth/1.4 (" + p.str("Build.DEVICE") + " " + p.str("Build.ID") + ")"
}

// DeviceConfig builds the DeviceConfigurationProto Play uses to decide which
// splits (ABI, density, features) this device gets.
func (p Profile) DeviceConfig() *playpb.DeviceConfigurationProto {
	features := p.list("Features")
	df := make([]*playpb.DeviceFeature, len(features))
	for i, f := range features {
		df[i] = &playpb.DeviceFeature{Name: proto.String(f), Value: proto.Int32(0)}
	}
	return &playpb.DeviceConfigurationProto{
		TouchScreen:            proto.Int32(int32(p.int("TouchScreen"))),
		Keyboard:               proto.Int32(int32(p.int("Keyboard"))),
		Navigation:             proto.Int32(int32(p.int("Navigation"))),
		ScreenLayout:           proto.Int32(int32(p.int("ScreenLayout"))),
		HasHardKeyboard:        proto.Bool(p.bool("HasHardKeyboard")),
		HasFiveWayNavigation:   proto.Bool(p.bool("HasFiveWayNavigation")),
		LowRamDevice:           proto.Int32(int32(p.intOr("LowRamDevice", 0))),
		MaxNumOfCpuCores:       proto.Int32(int32(p.intOr("MaxNumOfCPUCores", 8))),
		TotalMemoryBytes:       proto.Int64(int64(p.intOr("TotalMemoryBytes", 8589935000))),
		DeviceClass:            proto.Int32(0),
		ScreenDensity:          proto.Int32(int32(p.int("Screen.Density"))),
		ScreenWidth:            proto.Int32(int32(p.int("Screen.Width"))),
		ScreenHeight:           proto.Int32(int32(p.int("Screen.Height"))),
		NativePlatform:         p.list("Platforms"),
		SystemSharedLibrary:    p.list("SharedLibraries"),
		SystemAvailableFeature: features,
		SystemSupportedLocale:  p.list("Locales"),
		GlEsVersion:            proto.Int32(int32(p.int("GL.Version"))),
		GlExtension:            p.list("GL.Extensions"),
		DeviceFeature:          df,
	}
}

// CheckinRequest builds the AndroidCheckinRequest for a first check-in.
// locale is BCP 47 ("en-US"); now is the report time.
func (p Profile) CheckinRequest(locale string, now time.Time) *playpb.AndroidCheckinRequest {
	return &playpb.AndroidCheckinRequest{
		Id: proto.Int64(0),
		Checkin: &playpb.AndroidCheckinProto{
			Build: &playpb.AndroidBuildProto{
				Id:             proto.String(p.str("Build.FINGERPRINT")),
				Product:        proto.String(p.str("Build.HARDWARE")),
				Carrier:        proto.String(p.str("Build.BRAND")),
				Radio:          proto.String(p.str("Build.RADIO")),
				Bootloader:     proto.String(p.str("Build.BOOTLOADER")),
				Device:         proto.String(p.str("Build.DEVICE")),
				SdkVersion:     proto.Int32(int32(p.int("Build.VERSION.SDK_INT"))),
				Model:          proto.String(p.str("Build.MODEL")),
				Manufacturer:   proto.String(p.str("Build.MANUFACTURER")),
				BuildProduct:   proto.String(p.str("Build.PRODUCT")),
				Client:         proto.String(p.str("Client")),
				OtaInstalled:   proto.Bool(p.bool("OtaInstalled")),
				Timestamp:      proto.Int64(now.Unix()),
				GoogleServices: proto.Int32(int32(p.int("GSF.version"))),
			},
			LastCheckinMsec: proto.Int64(0),
			CellOperator:    proto.String(p.str("CellOperator")),
			SimOperator:     proto.String(p.str("SimOperator")),
			Roaming:         proto.String(p.str("Roaming")),
			UserNumber:      proto.Int32(0),
		},
		Locale:              proto.String(javaLocale(locale)),
		TimeZone:            proto.String(p.str("TimeZone")),
		Version:             proto.Int32(3),
		DeviceConfiguration: p.DeviceConfig(),
		Fragment:            proto.Int32(0),
	}
}

// javaLocale turns a BCP 47 tag into Java's Locale.toString() form (en_US).
func javaLocale(tag string) string {
	if tag == "" {
		return "en_US"
	}
	return strings.ReplaceAll(tag, "-", "_")
}

func (p Profile) bool(key string) bool {
	b, _ := strconv.ParseBool(strings.TrimSpace(p.Props[key]))
	return b
}

func (p Profile) intOr(key string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(p.Props[key])); err == nil {
		return n
	}
	return def
}
