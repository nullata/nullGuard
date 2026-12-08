// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package models

import "encoding/json"

// RotateClientKeysData is the request body for POST /api/v1/rotate-client-keys.
type RotateClientKeysData struct {
	ClientID json.Number `json:"clientId"`
	ServerID json.Number `json:"serverId"`
}
