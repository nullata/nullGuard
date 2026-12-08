// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package server

import (
	"errors"
	"fmt"
	"log"
	"net/http"

	"nullguard/internal/pkg/constants"
	"nullguard/internal/pkg/httputil"
	serverservice "nullguard/internal/service/server"
)

// RotateServerKeys replaces a server's keypair (#39). Every client of the
// server needs a new config afterward, so this is its own endpoint (never
// part of client rotation). The body is the deploy/stop/restart shape:
// serverId AND interfaceName must both match the row, which doubles as the
// API-side confirmation; the UI additionally makes the operator type the
// interface name. Ownership (#37) is enforced by validateAndGetServer and
// again inside the lock.
func RotateServerKeys(w http.ResponseWriter, r *http.Request) {
	server, ok := validateAndGetServer(w, r)
	if !ok {
		return
	}

	result, err := serverservice.RotateServerKeysLocked(*server)
	var applyErr *serverservice.ErrServerKeysRotatedApplyFailed
	switch {
	case errors.As(err, &applyErr):
		// the new keys ARE saved; only the restart failed
		log.Printf("Server keys rotated but apply failed: %v", err)
		httputil.SendJSONResponse(w, http.StatusInternalServerError, constants.StatusError,
			fmt.Sprintf("Server keys for %s were rotated and saved, but restarting the interface failed: %v. "+
				"Check the server logs and start the server again. %s",
				server.InterfaceName, applyErr.Err, clientsNeedConfigs(result.Clients)), nil)
		return
	case errors.Is(err, serverservice.ErrServerOwnedByOtherInstance):
		httputil.SendJSONResponse(w, http.StatusConflict, constants.StatusError, err.Error(), nil)
		return
	case err != nil:
		log.Printf("Error rotating server keys: %v", err)
		httputil.SendJSONResponse(w, http.StatusInternalServerError, constants.StatusError, err.Error(), nil)
		return
	}

	applied := "The server is not running; the new key takes effect when it is started."
	if result.Restarted {
		applied = "The server was restarted with the new key."
	}
	message := fmt.Sprintf("Server keys rotated for %s. %s %s",
		server.InterfaceName, applied, clientsNeedConfigs(result.Clients))
	httputil.SendJSONResponse(w, http.StatusOK, constants.StatusSuccess, message, nil)
}

// clientsNeedConfigs tells the operator how many configs must go out again.
func clientsNeedConfigs(n int) string {
	switch n {
	case 0:
		return "The server has no clients, so no configs need to be redistributed."
	case 1:
		return "Its 1 client needs its new config or QR code: the current config no longer connects."
	default:
		return fmt.Sprintf("All %d clients of this server need their new config or QR code: their current configs no longer connect.", n)
	}
}
