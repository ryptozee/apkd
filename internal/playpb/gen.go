// SPDX-License-Identifier: GPL-3.0-or-later

// Package playpb holds the minimal Google Play protobuf messages APKd speaks.
// The .proto files contain only the fields APKd uses; their message names and
// field numbers follow gplayapi's (Aurora OSS) definitions of Play's wire
// format. Regenerate with `go generate`
// (needs protoc and protoc-gen-go on PATH).
package playpb

//go:generate protoc --proto_path=. --go_out=. --go_opt=paths=source_relative checkin.proto header.proto timestamp.proto items.proto delivery.proto
