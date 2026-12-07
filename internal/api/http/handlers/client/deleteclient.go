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
)

// DeleteClient deletes a WireGuard client
func DeleteClient(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		httputil.SendJSONResponse(w, http.StatusMethodNotAllowed, constants.StatusError, "Method not allowed", nil)
		return
	}

	var rawData models.RawClientData
	if err := httputil.DecodeJsonObject(&rawData, w, r); err != nil {
		log.Printf("Error decoding JSON in DeleteClient: %v", err)
		httputil.SendJSONResponse(w, http.StatusBadRequest, constants.StatusError, "Invalid request body", nil)
		return
	}

	client, err := clientservice.ConvertRawToClient(rawData)
	if err != nil {
		log.Printf("Error converting raw data to client: %v", err)
		httputil.SendJSONResponse(w, http.StatusBadRequest, constants.StatusError, "Invalid data format", nil)
		return
	}

	if err := clientservice.DeleteClientByIDAndServerID(client.ID, client.ServerID); err != nil {
		if errors.Is(err, serverservice.ErrServerOwnedByOtherInstance) {
			httputil.SendJSONResponse(w, http.StatusConflict, constants.StatusError, err.Error(), nil)
			return
		}
		log.Printf("Error deleting client: %v", err)
		httputil.SendJSONResponse(w, http.StatusBadRequest, constants.StatusError, "There was a problem deleting the client", nil)
		return
	}

	// Remove the peer from the running interface live (wg syncconf) when
	// auto-apply is on. The DB row is already gone, so a failed apply keeps
	// the 200 but tells the operator a restart is needed.
	message := "Client deleted. Change will be applied when the server is restarted"
	if result, err := serverservice.ApplyClientChanges(int(client.ServerID)); err != nil {
		log.Printf("Client deleted but live apply failed: %v", err)
		message = "Client deleted, but removing it from the running server failed; check the server logs and restart the server to apply"
	} else {
		switch result {
		case serverservice.ApplySynced:
			message = "Client deleted. Removed from the running server without restarting it"
		case serverservice.ApplyRestarted:
			message = "Client deleted. Applied via a full server restart"
		}
	}

	httputil.SendJSONResponse(w, http.StatusOK, constants.StatusSuccess, message, nil)
}
