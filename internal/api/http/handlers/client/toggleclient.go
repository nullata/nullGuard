// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package client

import (
	"errors"
	"log"
	"net/http"

	"nullguard/internal/api/http/models"
	"nullguard/internal/pkg/constants"
	"nullguard/internal/pkg/httputil"
	clientservice "nullguard/internal/service/client"
	serverservice "nullguard/internal/service/server"

	"gorm.io/gorm"
)

// ToggleClientEnabled enables or disables a client without deleting it:
// the row, keys and IP allocation survive; a disabled client's peer is
// dropped from generated configs and from the running interface (forced
// live apply — revoking access does not wait for the AutoRestart flag),
// and its config/QR/zip download is refused until re-enabled.
// Mirrors the toggle-auto-restart convention: a set, not a flip, so the
// endpoint is idempotent.
func ToggleClientEnabled(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httputil.SendJSONResponse(w, http.StatusMethodNotAllowed, constants.StatusError, "Method not allowed", nil)
		return
	}

	var rawData models.ToggleClientData
	if err := httputil.DecodeJsonObject(&rawData, w, r); err != nil {
		log.Printf("Error decoding JSON in ToggleClientEnabled: %v", err)
		httputil.SendJSONResponse(w, http.StatusBadRequest, constants.StatusError, "Invalid request body", nil)
		return
	}

	clientID, err := httputil.ConvertJsonNumToIntPtr(rawData.ClientID)
	if err != nil || clientID == nil || *clientID <= 0 {
		httputil.SendJSONResponse(w, http.StatusBadRequest, constants.StatusError, "clientId is required", nil)
		return
	}

	serverID, err := httputil.ConvertJsonNumToIntPtr(rawData.ServerID)
	if err != nil || serverID == nil || *serverID <= 0 {
		httputil.SendJSONResponse(w, http.StatusBadRequest, constants.StatusError, "serverId is required", nil)
		return
	}

	// fail closed: a missing/misspelled "enabled" must never read as
	// false and silently revoke a live peer
	if rawData.Enabled == nil {
		httputil.SendJSONResponse(w, http.StatusBadRequest, constants.StatusError, "enabled is required", nil)
		return
	}

	dbErr := clientservice.SetClientDisabled(uint(*clientID), uint(*serverID), !*rawData.Enabled)
	if errors.Is(dbErr, serverservice.ErrServerOwnedByOtherInstance) {
		httputil.SendJSONResponse(w, http.StatusConflict, constants.StatusError, dbErr.Error(), nil)
		return
	}
	if errors.Is(dbErr, gorm.ErrRecordNotFound) {
		httputil.SendJSONResponse(w, http.StatusNotFound, constants.StatusError, "Client not found", nil)
		return
	}
	if dbErr != nil {
		log.Printf("Error toggling client enabled state: %v", dbErr)
		httputil.SendJSONResponse(w, http.StatusInternalServerError, constants.StatusError, "There was a problem while updating the client", nil)
		return
	}

	// Push the change to the running interface. Forced, unlike
	// create/update/delete: disabling is a revoke action, so it must not
	// wait for the AutoRestart flag. The DB change is committed either
	// way, so an apply failure stays a 200 with the outcome in `message`
	// (same convention as the other client mutations).
	result, applyErr := serverservice.ApplyClientChangesForced(int(*serverID))

	state := "enabled"
	if !*rawData.Enabled {
		state = "disabled"
	}

	message := "Client " + state + ". Server is not running; change is saved and takes effect when the server is started"
	if applyErr != nil {
		log.Printf("Client toggled but live apply failed: %v", applyErr)
		message = "Client " + state + ", but applying it to the running server failed; check the server logs and restart the server to apply"
	} else {
		switch result {
		case serverservice.ApplySynced:
			message = "Client " + state + ". Applied to the running server without restarting it"
		case serverservice.ApplyRestarted:
			message = "Client " + state + ". Applied via a full server restart"
		}
	}

	httputil.SendJSONResponse(w, http.StatusOK, constants.StatusSuccess, message, nil)
}
