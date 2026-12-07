// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package server

import (
	"errors"
	"fmt"
	"log"
	"net/http"

	"nullguard/internal/api/http/models"
	"nullguard/internal/infrastructure/config"
	"nullguard/internal/pkg/constants"
	"nullguard/internal/pkg/httputil"
	serverservice "nullguard/internal/service/server"

	"gorm.io/gorm"
)

// ReassignServer forcibly moves a server row's ownership (hosted_on) to a
// named instance, or clears it when hostedOn is "" (#37).
//
// It is the only sanctioned way to move a server between hosts, and it is
// deliberately column-only: it never runs a wg command. Stopping the old
// host's live interface is a separate, host-local action an admin takes on
// that host (and a host being decommissioned may be unreachable). The
// target instance will auto-start the interface once it owns the row.
//
// hostedOn is required (pointer): omitting it is a 400, so a malformed
// request can never silently un-own a server.
func ReassignServer(w http.ResponseWriter, r *http.Request) {
	var rawData models.ReassignServerData
	if err := httputil.DecodeJsonObject(&rawData, w, r); err != nil {
		log.Printf("Error decoding JSON in ReassignServer: %v", err)
		httputil.SendJSONResponse(w, http.StatusBadRequest, constants.StatusError, "Error parsing JSON", nil)
		return
	}

	serverID, err := httputil.ConvertJsonNumToIntPtr(rawData.ServerID)
	if err != nil || serverID == nil || *serverID <= 0 {
		httputil.SendJSONResponse(w, http.StatusBadRequest, constants.StatusError, "serverId is required", nil)
		return
	}
	if rawData.HostedOn == nil {
		httputil.SendJSONResponse(w, http.StatusBadRequest, constants.StatusError, "hostedOn is required (use \"\" to release ownership)", nil)
		return
	}
	target := *rawData.HostedOn
	if target != "" && !config.IsValidInstanceName(target) {
		httputil.SendJSONResponse(w, http.StatusBadRequest, constants.StatusError,
			"hostedOn must be a hostname-like instance name (max 64 chars), or \"\" to release", nil)
		return
	}
	if !config.OwnershipActive() {
		httputil.SendJSONResponse(w, http.StatusBadRequest, constants.StatusError,
			"server ownership is disabled for this instance (set INSTANCE_NAME)", nil)
		return
	}

	server, err := serverservice.GetServerByID(*serverID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			httputil.SendJSONResponse(w, http.StatusNotFound, constants.StatusError, "Server not found", nil)
			return
		}
		log.Printf("Error fetching server for reassign: %v", err)
		httputil.SendJSONResponse(w, http.StatusInternalServerError, constants.StatusError, "Could not find requested server", nil)
		return
	}

	from := serverservice.HostOf(server) // read before the mutation for the message

	// #37: moving ownership is a database-only act, so a still-running
	// interface on the current owner keeps serving the same keypair. When
	// the current owner is THIS instance we can see that directly and
	// refuse: otherwise the new owner auto-starts the interface while this
	// host still runs it — the same keypair and port on two hosts — and
	// this host's next boot force-adopts the row back. Stop it here first.
	if serverservice.IsLocalHost(server) {
		isActive, err := serverservice.IsServerActive(server)
		if err != nil {
			log.Printf("Error checking interface state for reassign: %v", err)
			httputil.SendJSONResponse(w, http.StatusInternalServerError, constants.StatusError, "Could not check server status", nil)
			return
		}
		if isActive {
			httputil.SendJSONResponse(w, http.StatusConflict, constants.StatusError,
				fmt.Sprintf("interface %s is running on this instance; stop it before reassigning ownership", server.InterfaceName), nil)
			return
		}
	}

	if err := serverservice.ReassignOwnership(server, target); err != nil {
		log.Printf("Error reassigning server %d: %v", *serverID, err)
		httputil.SendJSONResponse(w, http.StatusInternalServerError, constants.StatusError, "Could not reassign server ownership", nil)
		return
	}
	var message string
	if target == "" {
		message = fmt.Sprintf("Ownership of %s released (was: %s)", server.InterfaceName, orNone(from))
	} else {
		message = fmt.Sprintf("Ownership of %s moved to %s (was: %s)", server.InterfaceName, target, orNone(from))
	}
	if from != "" && !serverservice.IsLocalHost(server) {
		// The old owner is a different host: we cannot see or stop its
		// interface from here. Say so loudly instead of silently leaving
		// two hosts able to run the keypair.
		message += fmt.Sprintf(" — WARNING: if instance %q is still running this interface, stop it there; "+
			"otherwise %s may start it again and both hosts will serve the same keypair", from, target)
	}
	log.Printf("Reassign: %s", message)
	httputil.SendJSONResponse(w, http.StatusOK, constants.StatusSuccess, message, nil)
}

func orNone(s string) string {
	if s == "" {
		return "unowned"
	}
	return s
}
