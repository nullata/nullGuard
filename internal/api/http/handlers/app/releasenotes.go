// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package app

import (
	"log"
	"net/http"

	"nullguard/internal/api/http/middleware"
	"nullguard/internal/infrastructure/version"
	"nullguard/internal/pkg/constants"
	"nullguard/internal/pkg/httputil"
	"nullguard/internal/service/releasenotes"
)

// ReleaseNotesData is the payload of GET /api/v1/release-notes.
type ReleaseNotesData struct {
	Version string `json:"version"`
	HTML    string `json:"html"`   // escaped server-side; "" when there are no notes
	Unseen  bool   `json:"unseen"` // only ever true for a browser session
}

// sessionAdminID returns the admin id of the browser session, if any.
// Bearer-token requests have no session, so they never count as "seeing"
// the notes.
func sessionAdminID(r *http.Request) (uint, bool) {
	sess, _ := middleware.Store.Get(r, "auth") // err safe to ignore: gorilla returns a valid empty session on decode failure
	adminID, ok := sess.Values["admin_id"].(uint)
	return adminID, ok
}

// GetReleaseNotesHandler returns the running version's release notes and
// whether the signed-in admin has yet to see them.
func GetReleaseNotesHandler(w http.ResponseWriter, r *http.Request) {
	v := version.Get()
	data := ReleaseNotesData{Version: v, HTML: releasenotes.HTML(v)}

	if adminID, ok := sessionAdminID(r); ok {
		unseen, err := releasenotes.Unseen(adminID, v)
		if err != nil {
			// not fatal: the notes still show from the footer link
			log.Printf("Error checking release notes state for admin %d: %v", adminID, err)
		}
		data.Unseen = unseen
	}

	httputil.SendJSONResponse(w, http.StatusOK, constants.StatusSuccess, "Release notes", data)
}

// MarkReleaseNotesSeenHandler records that the signed-in admin has seen the
// running version's notes. Session auth only, like token management.
func MarkReleaseNotesSeenHandler(w http.ResponseWriter, r *http.Request) {
	adminID, ok := sessionAdminID(r)
	if !ok {
		httputil.SendJSONResponse(w, http.StatusUnauthorized, constants.StatusError, "Unauthorized", nil)
		return
	}

	if err := releasenotes.MarkSeen(adminID, version.Get()); err != nil {
		log.Printf("Error marking release notes seen for admin %d: %v", adminID, err)
		httputil.SendJSONResponse(w, http.StatusInternalServerError, constants.StatusError, "Could not save release notes state", nil)
		return
	}

	httputil.SendJSONResponse(w, http.StatusOK, constants.StatusSuccess, "Release notes marked as seen", nil)
}
