// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package models

import "encoding/json"

// ToggleClientData is the request body for POST /api/v1/toggle-client-enabled.
// It is a set (enabled true/false), not a flip, so retries are idempotent.
// Enabled is a pointer so an omitted or misspelled field is a 400, not a
// silent false: defaulting it would silently disable (live-revoke) a
// client from a malformed request.
type ToggleClientData struct {
	ClientID json.Number `json:"clientId"`
	ServerID json.Number `json:"serverId"`
	Enabled  *bool       `json:"enabled"`
}
