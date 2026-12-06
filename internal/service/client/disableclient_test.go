// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package client

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/database"
	"nullguard/internal/testutil"

	"gorm.io/gorm"
)

// Every config-serving generator must refuse a disabled client at the
// SERVICE layer, so no handler (present or future) can leak the config of
// a revoked client. Table-driven over the three entry points.
func TestConfigGenerators_RefuseDisabledClient(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg7", "10.11.0.1/24", 51827)
	now := time.Now()

	cases := []struct {
		name   string
		client domain.Client
	}{
		{"disabled", domain.Client{
			Name: "traveler", PrivateKey: "P", AddressCidr: "10.11.0.5/32",
			AllowedIps: "10.11.0.0/24", ServerID: srv.ID, DisabledAt: &now,
		}},
		{"enabled control", domain.Client{
			Name: "traveler", PrivateKey: "P", AddressCidr: "10.11.0.5/32",
			AllowedIps: "10.11.0.0/24", ServerID: srv.ID,
		}},
	}

	for _, tc := range cases {
		_, errConfig := GenerateClientConfig(tc.client)
		_, errQR := GenerateQRCode(tc.client)
		_, _, errZip := CreateConfigZip(tc.client)

		if tc.name == "disabled" {
			for _, err := range []error{errConfig, errQR, errZip} {
				if !errors.Is(err, ErrClientDisabled) {
					t.Fatalf("disabled client: want ErrClientDisabled, got %v", err)
				}
			}
			continue
		}

		// control: enabled client must NOT be refused
		for _, err := range []error{errConfig, errQR, errZip} {
			if errors.Is(err, ErrClientDisabled) {
				t.Fatalf("enabled client wrongly refused: %v", err)
			}
			if err != nil {
				t.Fatalf("enabled client generator error: %v", err)
			}
		}
	}
}

// The list UI must keep disabled rows visible (with the flag) so they can
// be re-enabled without re-issuing keys/IP.
func TestMapClientsToRawData_CarriesDisabledState(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	clients := []domain.Client{
		{ID: 1, Name: "on", PublicKey: "PK1", AddressCidr: "10.8.0.2/32"},
		{ID: 2, Name: "off", PublicKey: "PK2", AddressCidr: "10.8.0.3/32", DisabledAt: &now},
	}

	raw := MapClientsToRawData(clients, nil)
	if len(raw) != 2 {
		t.Fatalf("mapped %d, want 2 (disabled rows stay visible)", len(raw))
	}
	if raw[0].Disabled || raw[0].DisabledAt != "" {
		t.Fatalf("enabled client mapped as disabled: %+v", raw[0])
	}
	if !raw[1].Disabled {
		t.Fatalf("disabled client not flagged: %+v", raw[1])
	}
	if raw[1].DisabledAt != now.Format(time.RFC3339) {
		t.Fatalf("disabledAt not carried: %q", raw[1].DisabledAt)
	}

	// JSON contract for the UI (client.js reads client.disabled / client.disabledAt)
	b, err := json.Marshal(raw[1])
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(b), `"disabled":true`) || !strings.Contains(string(b), `"disabledAt":"2026-11-20T12:00:00Z"`) {
		t.Fatalf("unexpected JSON: %s", b)
	}
}

// SetClientDisabled must toggle the column via a scoped update and leave
// keys/IP intact (repository-level behavior is covered in repository;
// this pins the service wrapper + gorm.ErrRecordNotFound propagation).
func TestSetClientDisabled(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg8", "10.12.0.1/24", 51828)
	c := domain.Client{
		ServerID: srv.ID, Name: "traveler", PublicKey: "pubT", PrivateKey: "privT",
		AddressCidr: "10.12.0.9/32", AllowedIps: "10.12.0.0/24",
	}
	if err := database.DB.Create(&c).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}

	if err := SetClientDisabled(c.ID, srv.ID, true); err != nil {
		t.Fatalf("disable: %v", err)
	}
	got, err := GetClientByIDAndServerID(domain.Client{ID: c.ID, ServerID: srv.ID})
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !got.IsDisabled() || got.PrivateKey != "privT" || got.AddressCidr != "10.12.0.9/32" {
		t.Fatalf("disable must flag and preserve the row: %+v", got)
	}

	if err := SetClientDisabled(c.ID, srv.ID, false); err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	got, err = GetClientByIDAndServerID(domain.Client{ID: c.ID, ServerID: srv.ID})
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got.IsDisabled() {
		t.Fatal("client should be enabled again")
	}

	// wrong server: not found, never a silent success
	if err := SetClientDisabled(c.ID, srv.ID+99, true); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("want ErrRecordNotFound, got %v", err)
	}
}
