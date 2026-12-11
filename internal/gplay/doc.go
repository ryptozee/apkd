// SPDX-License-Identifier: GPL-3.0-or-later

// Package gplay is APKd's minimal Google Play client for the anonymous lane:
// device registration (check-in + uploadDeviceConfig), app details
// (fdfe/getItems) and delivery (fdfe/delivery), each anonymous fdfe request
// signed with an x-ps-rh header and carrying the session's
// x-dfe-device-config-token, which makes Play target the uploaded device
// configuration (ABI, screen density) instead of the device model's stock one.
//
// Nothing here logs; errors never carry tokens, cookies, GSF ids or CDN URLs.
package gplay
