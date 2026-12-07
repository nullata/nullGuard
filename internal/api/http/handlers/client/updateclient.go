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

func UpdateClient(w http.ResponseWriter, r *http.Request) {
	rawData, ok := httputil.ValidateAndDecodeJSON[models.RawClientData](w, r, http.MethodPut)
	if !ok {
		return
	}

	newClient, err := clientservice.ConvertRawToClient(*rawData)
	if err != nil {
		log.Printf("Error converting raw data to client: %v", err)
		httputil.SendJSONResponse(w, http.StatusBadRequest, constants.StatusError, "Invalid data format", nil)
		return
	}

	if err := clientservice.Validate(&newClient); err != nil {
		log.Printf("Error during client field validation: %v", err)
		httputil.SendJSONResponse(w, http.StatusBadRequest, constants.StatusError, err.Error(), nil)
		return
	}

	oldClient, err := clientservice.GetClientByIDAndServerID(newClient)
	if err != nil {
		httputil.SendJSONResponse(w, http.StatusBadRequest, constants.StatusError, "Could not find requested client", nil)
		return
	}

	if err := clientservice.UpdateClient(&oldClient, newClient); err != nil {
		if errors.Is(err, serverservice.ErrServerOwnedByOtherInstance) {
			httputil.SendJSONResponse(w, http.StatusConflict, constants.StatusError, err.Error(), nil)
			return
		}
		log.Printf("Error updating client: %v", err)
		httputil.SendJSONResponse(w, http.StatusInternalServerError, constants.StatusError, "There was a problem while updating the client configuration", nil)
		return
	}

	clientservice.ClearClientSessionData(w, r)

	// Push the updated peer to the running interface live (wg syncconf) when
	// auto-apply is on; otherwise the change lands at the next restart.
	message := "Client updated. Changes will be applied after the server is restarted"
	if result, err := serverservice.ApplyClientChanges(int(newClient.ServerID)); err != nil {
		log.Printf("Client updated but live apply failed: %v", err)
		message = "Client updated, but applying it to the running server failed; check the server logs and restart the server to apply"
	} else {
		switch result {
		case serverservice.ApplySynced:
			message = "Client updated. Applied to the running server without restarting it"
		case serverservice.ApplyRestarted:
			message = "Client updated. Applied via a full server restart"
		}
	}

	httputil.SendJSONResponse(w, http.StatusOK, constants.StatusSuccess, message, nil)
}
