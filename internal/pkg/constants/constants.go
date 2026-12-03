// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package constants

const (
	WgServerConfExt = ".conf"

	// Fallbacks for WG_SERVER_DEFAULT_PORT / WG_SERVER_DEFAULT_KEEPALIVE
	// when unset or invalid; same values as docker-compose.yml and
	// .env.example.
	DefaultWgServerPort      = 51820
	DefaultWgServerKeepalive = 30
)
