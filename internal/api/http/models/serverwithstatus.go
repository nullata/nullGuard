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
	// DriftState (#5): how far this host's on-disk conf and running
	// interface are from the database (the single source of intent):
	// ok | pending | drifted | never-deployed | unknown | remote.
	DriftState string `json:"DriftState"`
	// DriftDetail is a short human summary for the badge tooltip: names
	// and counts only, never conf contents and never key material.
	DriftDetail string `json:"DriftDetail"`
}
