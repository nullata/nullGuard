// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package models

import "encoding/json"

type RawClientData struct {
	ID                 json.Number `json:"clientId"`
	Name               string      `json:"name"`
	PublicKey          string      `json:"publicKey"`
	PrivateKey         string      `json:"privateKey"`
	AddressCidr        string      `json:"address"`
	AllowedIps         string      `json:"allowedIps"`
	DnsServers         string      `json:"dnsServers"`
	FullTunnel         bool        `json:"fullTunnel"`
	Keepalive          json.Number `json:"keepalive"`
	Mtu                json.Number `json:"mtu,omitempty"` // optional; empty/absent = no MTU line in the client conf
	ServerID           json.Number `json:"serverId"`
	ServerSupernetCidr string      `json:"serverSupernet"`
	ExposedLans        string      `json:"exposedLans"`
	IsConnected        bool        `json:"isConnected"`
	LastHandshake      int64       `json:"lastHandshake"`
	TransferRx         int64       `json:"transferRx"`
	TransferTx         int64       `json:"transferTx"`
	Disabled           bool        `json:"disabled"`
	DisabledAt         string      `json:"disabledAt"`   // RFC3339 when disabled, "" when enabled
	KeyRotatedAt       string      `json:"keyRotatedAt"` // RFC3339 of the last key rotation, "" if never rotated

	// PresharedKeyEnabled is the tri-state PSK toggle state (#44):
	// true = a PSK is set for this client. The VALUE never appears in any
	// list payload — only this boolean. A dedicated endpoint
	// (POST /api/v1/client-psk) toggles it; it is deliberately NOT a
	// field on create/update, because "absent = off" would silently clear
	// the PSK for every existing API-token script and edit form that
	// does not send the field.
	PresharedKeyEnabled bool `json:"presharedKeyEnabled"`
	// PskChangedAt is RFC3339 of the last PSK enable/regenerate/disable,
	// "" if never. The UI uses it to flag "redistribute config".
	PskChangedAt string `json:"pskChangedAt"`
}
