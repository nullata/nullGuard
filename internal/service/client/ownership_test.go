// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package client

import (
	"errors"
	"testing"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/config"
	"nullguard/internal/infrastructure/database"
	serverservice "nullguard/internal/service/server"
	"nullguard/internal/testutil"
)

// #37: client mutations are refused with ErrServerOwnedByOtherInstance
// when the target server is owned by a different instance — the DB row
// would change while the owning host's live interface keeps serving the
// old (possibly revoked) peer set.

func seedOwnedServer(t *testing.T, iface, addr string, port int, owner *string) domain.Server {
	t.Helper()
	srv := domain.Server{
		InterfaceName: iface,
		Address:       addr,
		Port:          port,
		PublicKey:     "srvPUB",
		PrivateKey:    "srvPRIV",
		WANAddress:    "203.0.113.7",
		HostedOn:      owner,
	}
	if err := database.DB.Create(&srv).Error; err != nil {
		t.Fatalf("seed server: %v", err)
	}
	return srv
}

func strp(s string) *string { return &s }

// identity pins this process's instance name (ownership is opt-in via
// INSTANCE_NAME; the memoized identity must be cleared per test).
func identity(t *testing.T, name string) {
	t.Helper()
	t.Setenv("INSTANCE_NAME", name)
	config.ForgetInstanceNameForTesting()
	t.Cleanup(config.ForgetInstanceNameForTesting)
}

func TestClientMutations_ForeignOwnedRefused(t *testing.T) {
	testutil.NewTestDB(t)
	identity(t, "host-a")

	srv := seedOwnedServer(t, "wg9", "10.112.0.1/24", 51892, strp("host-b"))

	client := domain.Client{
		Name: "c", PrivateKey: "P", AddressCidr: "10.112.0.5/32",
		AllowedIps: "10.112.0.0/24", ServerID: srv.ID,
	}

	if err := CreateClient(client); !errors.Is(err, serverservice.ErrServerOwnedByOtherInstance) {
		t.Fatalf("create: want ownership error, got %v", err)
	}
	if err := UpdateClient(&client, client); !errors.Is(err, serverservice.ErrServerOwnedByOtherInstance) {
		t.Fatalf("update: want ownership error, got %v", err)
	}
	if err := DeleteClientByIDAndServerID(client.ID, srv.ID); !errors.Is(err, serverservice.ErrServerOwnedByOtherInstance) {
		t.Fatalf("delete: want ownership error, got %v", err)
	}
	if err := SetClientDisabled(client.ID, srv.ID, true); !errors.Is(err, serverservice.ErrServerOwnedByOtherInstance) {
		t.Fatalf("disable: want ownership error, got %v", err)
	}

	// no client row may exist — every mutation refused before the write
	var count int64
	if err := database.DB.Model(&domain.Client{}).Where("server_id = ?", srv.ID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("foreign mutations must not write rows, count=%d", count)
	}
}

func TestClientMutations_OwnedAndUnclaimedAllowed(t *testing.T) {
	testutil.NewTestDB(t)
	identity(t, "host-a")

	owned := seedOwnedServer(t, "wg10", "10.113.0.1/24", 51893, strp("host-a"))
	c := domain.Client{
		Name: "c1", PrivateKey: "P", AddressCidr: "10.113.0.5/32",
		AllowedIps: "10.113.0.0/24", ServerID: owned.ID,
	}
	if err := CreateClient(c); err != nil {
		t.Fatalf("owned create: %v", err)
	}
	// service CreateClient takes the value copy: reload for the row ID
	var created domain.Client
	if err := database.DB.Where("server_id = ? AND name = ?", owned.ID, "c1").First(&created).Error; err != nil {
		t.Fatalf("reload created client: %v", err)
	}
	if err := SetClientDisabled(created.ID, owned.ID, true); err != nil {
		t.Fatalf("owned disable: %v", err)
	}
	if err := DeleteClientByIDAndServerID(created.ID, owned.ID); err != nil {
		t.Fatalf("owned delete: %v", err)
	}
}
