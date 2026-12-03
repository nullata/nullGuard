// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/database"
	"nullguard/internal/infrastructure/version"
	"nullguard/internal/service/releasenotes"
	"nullguard/internal/testutil"
	"nullguard/internal/testutil/httpsess"
)

// setupNotes points the app at a temp VERSION and notes file. With
// withNotes=false the notes file has no section for the running version.
func setupNotes(t *testing.T, ver string, withNotes bool) uint {
	t.Helper()
	testutil.NewTestDB(t)
	httpsess.InitTestStore(t)

	dir := t.TempDir()
	vf := filepath.Join(dir, "VERSION")
	if err := os.WriteFile(vf, []byte(ver+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	notes := "# Release notes\n\n## [0.0.1] - old\n\n- Old.\n"
	if withNotes {
		notes = "# Release notes\n\n## [" + ver + "] - today\n\n### Added\n- **New thing**.\n" + notes[len("# Release notes\n"):]
	}
	nf := filepath.Join(dir, "RELEASE-NOTES.md")
	if err := os.WriteFile(nf, []byte(notes), 0o600); err != nil {
		t.Fatal(err)
	}
	prev := version.Get()
	version.ReadFrom(vf)
	releasenotes.LoadFrom(nf)
	t.Cleanup(func() {
		pf := filepath.Join(t.TempDir(), "VERSION")
		_ = os.WriteFile(pf, []byte(prev), 0o600)
		version.ReadFrom(pf)
		releasenotes.LoadFrom(filepath.Join(t.TempDir(), "none.md"))
	})

	admin := domain.Admin{Username: "admin", PasswordHash: "x"}
	if err := database.DB.Create(&admin).Error; err != nil {
		t.Fatalf("create admin: %v", err)
	}
	return admin.ID
}

func getNotes(t *testing.T, req *http.Request) ReleaseNotesData {
	t.Helper()
	rec := httptest.NewRecorder()
	GetReleaseNotesHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Status string           `json:"status"`
		Data   ReleaseNotesData `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body.String())
	}
	return resp.Data
}

func TestReleaseNotes_UnseenUntilMarkedSeen(t *testing.T) {
	adminID := setupNotes(t, "9.1.0", true)

	data := getNotes(t, httpsess.AuthedRequest(t, http.MethodGet, "/api/v1/release-notes", adminID))
	if data.Version != "9.1.0" || !data.Unseen {
		t.Fatalf("fresh admin should see unseen notes: %+v", data)
	}
	if data.HTML == "" || !strings.Contains(data.HTML, "<strong>New thing</strong>") {
		t.Fatalf("notes not rendered: %q", data.HTML)
	}

	rec := httptest.NewRecorder()
	MarkReleaseNotesSeenHandler(rec, httpsess.AuthedRequest(t, http.MethodPost, "/api/v1/release-notes/seen", adminID))
	if rec.Code != http.StatusOK {
		t.Fatalf("seen status = %d, body %s", rec.Code, rec.Body.String())
	}

	if data := getNotes(t, httpsess.AuthedRequest(t, http.MethodGet, "/api/v1/release-notes", adminID)); data.Unseen {
		t.Fatalf("notes still unseen after marking seen: %+v", data)
	}

	var admin domain.Admin
	if err := database.DB.First(&admin, adminID).Error; err != nil {
		t.Fatal(err)
	}
	if admin.LastSeenReleaseNotes == nil || *admin.LastSeenReleaseNotes != "9.1.0" {
		t.Fatalf("stored version = %v, want 9.1.0", admin.LastSeenReleaseNotes)
	}
	if admin.PasswordHash != "x" {
		t.Fatal("marking seen touched other admin columns")
	}
}

// After an upgrade the stored version no longer matches, so the modal opens
// again once.
func TestReleaseNotes_NewVersionIsUnseenAgain(t *testing.T) {
	adminID := setupNotes(t, "9.2.0", true)
	old := "9.1.0"
	if err := database.DB.Model(&domain.Admin{}).Where("id = ?", adminID).
		Update("last_seen_release_notes", old).Error; err != nil {
		t.Fatal(err)
	}
	if data := getNotes(t, httpsess.AuthedRequest(t, http.MethodGet, "/api/v1/release-notes", adminID)); !data.Unseen {
		t.Fatalf("upgraded version should be unseen: %+v", data)
	}
}

// No section for the running version: nothing to auto-open.
func TestReleaseNotes_NoNotesNeverUnseen(t *testing.T) {
	adminID := setupNotes(t, "9.3.0", false)
	data := getNotes(t, httpsess.AuthedRequest(t, http.MethodGet, "/api/v1/release-notes", adminID))
	if data.HTML != "" || data.Unseen {
		t.Fatalf("no notes must not be unseen: %+v", data)
	}
}

// Bearer-token requests carry no session: they can read the notes but never
// get unseen=true and can't mark them seen.
func TestReleaseNotes_NoSession(t *testing.T) {
	setupNotes(t, "9.1.0", true)

	data := getNotes(t, httptest.NewRequest(http.MethodGet, "/api/v1/release-notes", nil))
	if data.Unseen || data.HTML == "" {
		t.Fatalf("sessionless read: %+v", data)
	}

	rec := httptest.NewRecorder()
	MarkReleaseNotesSeenHandler(rec, httptest.NewRequest(http.MethodPost, "/api/v1/release-notes/seen", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("sessionless mark-seen status = %d, want 401", rec.Code)
	}
}

func TestReleaseNotes_MarkSeenUnknownAdminFails(t *testing.T) {
	setupNotes(t, "9.1.0", true)
	rec := httptest.NewRecorder()
	MarkReleaseNotesSeenHandler(rec, httpsess.AuthedRequest(t, http.MethodPost, "/api/v1/release-notes/seen", 9999))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 for a missing admin row", rec.Code)
	}
}
