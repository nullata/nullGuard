// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package domain

import "time"

type Client struct {
	ID          uint    `gorm:"primaryKey"`
	Name        string  `gorm:"type:varchar(255);not null"`
	PublicKey   string  `gorm:"type:text;not null"`
	PrivateKey  string  `gorm:"type:text;not null"`
	AddressCidr string  `gorm:"type:varchar(100);not null;uniqueIndex:clients_unique_address"`
	AllowedIps  string  `gorm:"type:varchar(100);not null"`
	DnsServers  string  `gorm:"type:varchar(100);not null;default:''"`
	FullTunnel  bool    `gorm:"not null"`
	Keepalive   int     `gorm:"type:int;not null;default:30"`
	ServerID    uint    `gorm:"not null;index:clients_server_FK"` // foreign key reference to the `server` table
	ExposedLans *string `gorm:"type:text"`                        // CIDRs of LANs reachable through this client (server-side route)
	Mtu         *int    `gorm:"type:int"`                         // client-side MTU; NULL = not set, no MTU line in the client conf

	// DisabledAt is the soft-disable marker (same house pattern as
	// ApiToken.RevokedAt): NULL means enabled. A disabled client keeps
	// its row, keys and IP allocation, but is omitted from generated
	// server configs (so its peer is dropped from running interfaces via
	// syncconf) and its config/QR/zip download is refused. No index:
	// nothing queries on this column (clients are always listed per
	// server), unlike RevokedAt where token lookups filter on it.
	DisabledAt *time.Time

	// KeyRotatedAt records the last in-place key rotation (NULL = never
	// rotated since creation). Informational only: the rotation itself is
	// the keypair swap, and configs/QRs are rendered from the row on every
	// request, so there is no config version to bump.
	KeyRotatedAt *time.Time

	// PresharedKey is the per-client WireGuard preshared key (32 bytes,
	// base64; byte-identical to `wg genpsk` output). NULL = off (opt-in
	// feature, off by default). The same value is emitted in the server's
	// [Peer] block and in this client's generated .conf/QR; it is always
	// generated server-side (crypto/rand + base64) — user input is never
	// accepted, because a value containing a newline could inject conf
	// lines that run as root via wg-quick's PostUp.
	// json:"-" so an accidental json.Marshal(client) cannot serialize a
	// secret. Client is never marshalled directly today (the API maps it
	// through models.RawClientData, which carries a boolean), so this is
	// defence in depth against a future handler that forgets.
	PresharedKey *string `json:"-"`

	// PskChangedAt stamps the last enable/regenerate/disable of the PSK.
	// Informational: the UI uses it to flag that the client's already
	// distributed config is stale (a PSK change breaks the handshake
	// within ~2–3 minutes, once the session rekeys).
	PskChangedAt *time.Time
}

// IsDisabled reports whether the client is currently disabled.
func (c *Client) IsDisabled() bool {
	return c.DisabledAt != nil
}

// HasPresharedKey reports whether a PSK is enabled for this client.
func (c *Client) HasPresharedKey() bool {
	return c.PresharedKey != nil && *c.PresharedKey != ""
}

func (Client) TableName() string {
	return "client"
}
