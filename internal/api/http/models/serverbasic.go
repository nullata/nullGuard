// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package models

type ServerBasic struct {
	ID            uint   `json:"id"`
	InterfaceName string `json:"interfaceName"`
	Address       string `json:"address"`
	// HostedOn (#37): owning instance name, nil = unclaimed. Rendered into
	// the searchable-select labels so admins can tell at a glance which
	// servers belong to this instance and which live elsewhere.
	HostedOn *string `json:"hostedOn"`
}
