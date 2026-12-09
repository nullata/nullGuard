// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package models

import "encoding/json"

// ClientPskData is the request body for POST /api/v1/client-psk — the
// tri-state PSK toggle (#44). It is a DEDICATED endpoint on purpose:
// the PSK is not a field on create/update-client, because update decodes
// the whole RawClientData and "absent = off" would silently clear the PSK
// for every existing API-token script and edit form that doesn't send it.
// Action is "off" (clear) or "generate" (new PSK; regenerate when one is
// already set). The PSK value itself is always generated server-side and
// never accepted from the client.
type ClientPskData struct {
	ClientID json.Number `json:"clientId"`
	ServerID json.Number `json:"serverId"`
	Action   string      `json:"action"`
}
