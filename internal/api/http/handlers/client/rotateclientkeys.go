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

// RotateClientKeys replaces a client's keypair in place (#39) and pushes the
// change to the running interface. The old public key leaves the peer set,
// which is what revokes a leaked config; the client keeps its ID, IP and
// settings. Forced apply, like the enable/disable toggle: rotation is a
// revoke action, so it must not wait for the AutoRestart flag. Other
// clients' tunnels are untouched (syncconf, see ApplyClientChanges).
func RotateClientKeys(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httputil.SendJSONResponse(w, http.StatusMethodNotAllowed, constants.StatusError, "Method not allowed", nil)
		return
	}

	var rawData models.RotateClientKeysData
	if err := httputil.DecodeJsonObject(&rawData, w, r); err != nil {
		log.Printf("Error decoding JSON in RotateClientKeys: %v", err)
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

	dbErr := clientservice.RotateClientKeys(uint(*clientID), uint(*serverID))
	if errors.Is(dbErr, serverservice.ErrServerOwnedByOtherInstance) {
		httputil.SendJSONResponse(w, http.StatusConflict, constants.StatusError, dbErr.Error(), nil)
		return
	}
	if errors.Is(dbErr, gorm.ErrRecordNotFound) {
		httputil.SendJSONResponse(w, http.StatusNotFound, constants.StatusError, "Client not found", nil)
		return
	}
	if dbErr != nil {
		log.Printf("Error rotating client keys: %v", dbErr)
		httputil.SendJSONResponse(w, http.StatusInternalServerError, constants.StatusError, "There was a problem while rotating the client keys", nil)
		return
	}

	// The new keys are committed either way, so an apply failure stays a
	// 200 with the outcome in `message` (same convention as the toggle).
	result, applyErr := serverservice.ApplyClientChangesForced(int(*serverID))

	message := "Client keys rotated. Server is not running; the old key stops working when the server is started. Distribute the new config"
	if applyErr != nil {
		log.Printf("Client keys rotated but live apply failed: %v", applyErr)
		message = "Client keys rotated, but applying them to the running server failed: the OLD key may still be accepted. Check the server logs and restart the server"
	} else {
		switch result {
		case serverservice.ApplySynced:
			message = "Client keys rotated. The old key no longer works; other clients were not disturbed. Distribute the new config"
		case serverservice.ApplyRestarted:
			message = "Client keys rotated via a full server restart. The old key no longer works. Distribute the new config"
		}
	}

	httputil.SendJSONResponse(w, http.StatusOK, constants.StatusSuccess, message, nil)
}
