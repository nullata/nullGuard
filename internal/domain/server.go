// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package domain

import "time"

type Server struct {
	ID               uint    `gorm:"primaryKey"`
	InterfaceName    string  `gorm:"type:varchar(100);not null;uniqueIndex:server_unique_name"`
	Comment          string  `gorm:"type:varchar(255)"`
	Address          string  `gorm:"type:varchar(100);not null;uniqueIndex:server_unique_address"`
	Port             int     `gorm:"not null;uniqueIndex:server_unique_port"`
	PublicKey        string  `gorm:"type:text;not null"`
	PrivateKey       string  `gorm:"type:text;not null"`
	PostUp           *string `gorm:"type:text"`
	PostDown         *string `gorm:"type:text"`
	WANAddress       string  `gorm:"type:varchar(100);not null"`
	SupernetCidr     *string `gorm:"type:varchar(100)"`
	BridgeNetworks   *string `gorm:"type:text"`
	DefaultKeepalive *int    `gorm:"type:int"`
	AutoRestart      bool    `gorm:"default:false"`
	// HostedOn is the instance identity (config.InstanceName) that owns this
	// server: the only instance allowed to deploy/mutate it (#37). NULL =
	// unassigned; the first deploy claims it atomically. Indexes intentionally
	// omitted: nothing queries by hosted_on alone at meaningful scale
	// (auto-start fetches all rows anyway).
	HostedOn *string `gorm:"type:varchar(64)"`
	// KeyRotatedAt records the last server key rotation (NULL = never
	// rotated since creation). Informational only.
	KeyRotatedAt *time.Time
}

func (Server) TableName() string {
	return "server"
}
