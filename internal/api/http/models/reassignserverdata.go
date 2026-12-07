// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package models

import "encoding/json"

// ReassignServerData is the request body for POST /api/v1/reassign-server
// (#37). HostedOn is a pointer so an omitted field is a 400, not a silent
// release: defaulting it to "" would un-own a server from a malformed
// request. Explicit "" clears ownership (decommissioned host / hand the
// server to whoever deploys next); a name assigns ownership to that
// instance (typical: the new host after moving a server, or fixing an
// orphaned claim after a container was recreated with a different
// INSTANCE_NAME).
type ReassignServerData struct {
	ServerID json.Number `json:"serverId"`
	HostedOn *string     `json:"hostedOn"`
}
