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
}

// IsDisabled reports whether the client is currently disabled.
func (c *Client) IsDisabled() bool {
	return c.DisabledAt != nil
}

func (Client) TableName() string {
	return "client"
}
