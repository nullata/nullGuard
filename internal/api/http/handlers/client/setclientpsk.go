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

// SetClientPsk enables, regenerates, or clears a client's preshared key
// (#44) and pushes the change to the running interface. Like key
// rotation this is a revoke action on the already-distributed config:
// forced apply, because a PSK change must not wait for the AutoRestart
// flag. The handshake of that client fails (silently) until it re-imports
// its new config; existing sessions keep passing traffic for ~2–3 minutes
// (next rekey), so the change does not read as "broken" immediately.
func SetClientPsk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httputil.SendJSONResponse(w, http.StatusMethodNotAllowed, constants.StatusError, "Method not allowed", nil)
		return
	}

	var rawData models.ClientPskData
	if err := httputil.DecodeJsonObject(&rawData, w, r); err != nil {
		log.Printf("Error decoding JSON in SetClientPsk: %v", err)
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

	action := clientservice.PskAction(rawData.Action)
	if action != clientservice.PskActionOff && action != clientservice.PskActionGenerate {
		httputil.SendJSONResponse(w, http.StatusBadRequest, constants.StatusError, "action must be \"off\" or \"generate\"", nil)
		return
	}

	changed, dbErr := clientservice.SetClientPresharedKey(uint(*clientID), uint(*serverID), action)
	if errors.Is(dbErr, serverservice.ErrServerOwnedByOtherInstance) {
		httputil.SendJSONResponse(w, http.StatusConflict, constants.StatusError, dbErr.Error(), nil)
		return
	}
	if errors.Is(dbErr, gorm.ErrRecordNotFound) {
		httputil.SendJSONResponse(w, http.StatusNotFound, constants.StatusError, "Client not found", nil)
		return
	}
	if dbErr != nil {
		// the error text can only ever contain the action string or the
		// generator's failure — never a PSK value (the value is written
		// by the repository from the generated string, never logged)
		log.Printf("Error setting client preshared key: %v", dbErr)
		httputil.SendJSONResponse(w, http.StatusInternalServerError, constants.StatusError, "There was a problem while updating the client's preshared key", nil)
		return
	}

	// The PSK change is committed either way, so an apply failure stays a
	// 200 with the outcome in `message` (same convention as rotate/toggle).
	result, applyErr := serverservice.ApplyClientChangesForced(int(*serverID))

	// "off" on a client that never had a PSK changed nothing: no key to
	// remove, no handshake to break. Say so instead of telling the
	// operator to redistribute a config that is already current.
	if action == clientservice.PskActionOff && !changed {
		httputil.SendJSONResponse(w, http.StatusOK, constants.StatusSuccess,
			"Client preshared key was already off; nothing changed", nil)
		return
	}

	redistribute := "Distribute the new config to the device"
	var message string
	switch action {
	case clientservice.PskActionOff:
		message = "Client preshared key cleared. The device must re-import its config (without a PSK) or it cannot connect anymore"
	case clientservice.PskActionGenerate:
		message = "Client preshared key set. " + redistribute + ": the device's current config no longer handshakes"
	}
	if applyErr != nil {
		log.Printf("Client PSK updated but live apply failed: %v", applyErr)
		message += ", but applying it to the running server failed: the interface may still hold the previous PSK state. Check the server logs and restart the server"
	} else {
		switch result {
		case serverservice.ApplySynced:
			message += ". Other clients were not disturbed"
		case serverservice.ApplyRestarted:
			// A restart is not the gentle syncconf path: there is no
			// rekey grace period, so every tunnel — this client's and
			// every other one's — drops at once and reconnects on its
			// next handshake.
			message += " (applied via a full server restart: all tunnels dropped immediately and reconnect automatically)"
		}
	}

	httputil.SendJSONResponse(w, http.StatusOK, constants.StatusSuccess, message, nil)
}
