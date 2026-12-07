// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package models

import "nullguard/internal/domain"

type ServerWithStatus struct {
	domain.Server
	IsActive bool `json:"IsActive"`
	// IsLocal (#37): true when this instance owns (or could claim) the
	// server, i.e. lifecycle controls in the UI apply to it. Computed
	// server-side so the browser never needs the instance identity.
	IsLocal bool `json:"IsLocal"`
}
