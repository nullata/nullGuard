// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package client

import (
	"errors"
	"strings"
	"testing"
	"time"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/database"
	serverservice "nullguard/internal/service/server"
	"nullguard/internal/testutil"

	"gorm.io/gorm"
)

// Tests for in-place client key rotation (#39): new keypair, same row/ID/IP/
// settings; disabled stays disabled; foreign-owned and unknown clients are
// refused; a key-generation failure writes nothing.

// stubClientKeys replaces the keypair seam. wg output ends in a newline,
// so the stub does too: RotateClientKeys must trim it.
func stubClientKeys(t *testing.T, priv, pub string, err error) {
	t.Helper()
	orig := generateClientKeys
	generateClientKeys = func(string) (string, string, error) {
		return priv + "\n", pub + "\n", err
	}
	t.Cleanup(func() { generateClientKeys = orig })
}

func seedRotateClient(t *testing.T, srvID uint, disabled bool) domain.Client {
	t.Helper()
	lans := "192.168.50.0/24"
	c := domain.Client{
		ServerID: srvID, Name: "phone", PublicKey: "oldPub", PrivateKey: "oldPriv",
		AddressCidr: "10.13.0.9/32", AllowedIps: "10.13.0.0/24", DnsServers: "1.1.1.1",
		FullTunnel: true, Keepalive: 25, ExposedLans: &lans,
	}
	if disabled {
		now := time.Now()
		c.DisabledAt = &now
	}
	if err := database.DB.Create(&c).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}
	return c
}

func TestRotateClientKeys_SwapsKeysKeepsEverythingElse(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg8", "10.13.0.1/24", 51829)
	before := seedRotateClient(t, srv.ID, false)
	stubClientKeys(t, "newPriv", "newPub", nil)

	if err := RotateClientKeys(before.ID, srv.ID); err != nil {
		t.Fatalf("rotate: %v", err)
	}

	after, err := GetClientByIDAndServerID(domain.Client{ID: before.ID, ServerID: srv.ID})
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if after.PublicKey != "newPub" || after.PrivateKey != "newPriv" {
		t.Fatalf("keys not swapped (or not trimmed): pub=%q priv=%q", after.PublicKey, after.PrivateKey)
	}
	if after.KeyRotatedAt == nil {
		t.Fatal("KeyRotatedAt not stamped")
	}
	// identity and settings survive: that is the point of rotating in place
	// instead of disable + recreate
	if after.ID != before.ID || after.AddressCidr != before.AddressCidr || after.AllowedIps != before.AllowedIps ||
		after.DnsServers != before.DnsServers || after.FullTunnel != before.FullTunnel ||
		after.Keepalive != before.Keepalive || after.Name != before.Name ||
		after.ExposedLans == nil || *after.ExposedLans != *before.ExposedLans {
		t.Fatalf("rotation changed more than the keys:\nbefore %+v\nafter  %+v", before, after)
	}
	if after.IsDisabled() {
		t.Fatal("rotation disabled an enabled client")
	}

	// the next config download already carries the new key: nothing to version
	conf, err := GenerateClientConfig(after)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	if !strings.Contains(conf, "PrivateKey = newPriv") || strings.Contains(conf, "oldPriv") {
		t.Fatalf("config does not carry the rotated key:\n%s", conf)
	}
}

func TestRotateClientKeys_DisabledClientStaysDisabled(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg8", "10.13.0.1/24", 51829)
	before := seedRotateClient(t, srv.ID, true)
	stubClientKeys(t, "newPriv", "newPub", nil)

	if err := RotateClientKeys(before.ID, srv.ID); err != nil {
		t.Fatalf("rotate: %v", err)
	}
	after, err := GetClientByIDAndServerID(domain.Client{ID: before.ID, ServerID: srv.ID})
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !after.IsDisabled() {
		t.Fatal("rotation re-enabled a disabled client")
	}
	if after.PublicKey != "newPub" {
		t.Fatalf("disabled client keys not rotated: %q", after.PublicKey)
	}
}

func TestRotateClientKeys_NotFoundOrWrongServer(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg8", "10.13.0.1/24", 51829)
	other := seedUtilServer(t, "wg9", "10.14.0.1/24", 51830)
	c := seedRotateClient(t, srv.ID, false)
	stubClientKeys(t, "newPriv", "newPub", nil)

	if err := RotateClientKeys(c.ID+100, srv.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("unknown client: want ErrRecordNotFound, got %v", err)
	}
	// right client id, wrong server: must not touch the row
	if err := RotateClientKeys(c.ID, other.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("client of another server: want ErrRecordNotFound, got %v", err)
	}
	got, _ := GetClientByIDAndServerID(domain.Client{ID: c.ID, ServerID: srv.ID})
	if got.PublicKey != "oldPub" || got.KeyRotatedAt != nil {
		t.Fatalf("row changed through the wrong server: %+v", got)
	}
}

func TestRotateClientKeys_KeygenFailureWritesNothing(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg8", "10.13.0.1/24", 51829)
	c := seedRotateClient(t, srv.ID, false)

	for name, stub := range map[string]func(){
		"error":     func() { stubClientKeys(t, "", "", errors.New("wg missing")) },
		"empty key": func() { stubClientKeys(t, "", "", nil) },
	} {
		stub()
		if err := RotateClientKeys(c.ID, srv.ID); err == nil {
			t.Fatalf("%s: want an error", name)
		}
		got, _ := GetClientByIDAndServerID(domain.Client{ID: c.ID, ServerID: srv.ID})
		if got.PublicKey != "oldPub" || got.PrivateKey != "oldPriv" || got.KeyRotatedAt != nil {
			t.Fatalf("%s: row changed despite keygen failure: %+v", name, got)
		}
	}
}

func TestRotateClientKeys_ForeignOwnedRefused(t *testing.T) {
	testutil.NewTestDB(t)
	identity(t, "host-a")
	srv := seedOwnedServer(t, "wg9", "10.112.0.1/24", 51892, strp("host-b"))
	c := seedRotateClient(t, srv.ID, false)
	stubClientKeys(t, "newPriv", "newPub", nil)

	if err := RotateClientKeys(c.ID, srv.ID); !errors.Is(err, serverservice.ErrServerOwnedByOtherInstance) {
		t.Fatalf("want ErrServerOwnedByOtherInstance, got %v", err)
	}
	got, _ := GetClientByIDAndServerID(domain.Client{ID: c.ID, ServerID: srv.ID})
	if got.PublicKey != "oldPub" {
		t.Fatal("foreign-owned client was rotated")
	}
}

func TestMapClientsToRawData_CarriesKeyRotatedAt(t *testing.T) {
	at := time.Date(2026, 12, 8, 9, 30, 0, 0, time.UTC)
	raw := MapClientsToRawData([]domain.Client{
		{ID: 1, Name: "never", PublicKey: "A"},
		{ID: 2, Name: "rotated", PublicKey: "B", KeyRotatedAt: &at},
	}, nil)
	if raw[0].KeyRotatedAt != "" {
		t.Fatalf("never-rotated client has keyRotatedAt %q", raw[0].KeyRotatedAt)
	}
	if raw[1].KeyRotatedAt != "2026-12-08T09:30:00Z" {
		t.Fatalf("keyRotatedAt = %q", raw[1].KeyRotatedAt)
	}
}
