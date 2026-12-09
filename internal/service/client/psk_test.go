// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package client

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/database"
	"nullguard/internal/repository"
	serverservice "nullguard/internal/service/server"
	"nullguard/internal/testutil"

	"gorm.io/gorm"
)

// Tests for the per-client preshared key (#44): generate/off/regenerate
// write only the two PSK columns, stamp psk_changed_at, refuse unknown
// actions and foreign-owned servers, and write nothing when key generation
// fails.

// stubClientPsk replaces the PSK generator seam so tests can assert the
// stored value without depending on crypto/rand.
func stubClientPsk(t *testing.T, key string, err error) {
	t.Helper()
	orig := generateClientPsk
	generateClientPsk = func() (string, error) { return key, err }
	t.Cleanup(func() { generateClientPsk = orig })
}

const (
	pskA = "QaJdMO9zGA+mS+sKABCwrJXM+IJC+NariMtpmuXQ3pY="
	pskB = "9kw2J1GeP6Tf9GVh7WPE+FOt7pgIBMzrmh0V2LMfZxY="
)

// ptr is the &string helper for seeding/asserting the nullable column.
func ptr(s string) *string { return &s }

func seedPskClient(t *testing.T, srvID uint, psk *string) domain.Client {
	t.Helper()
	c := domain.Client{
		ServerID: srvID, Name: "phone", PublicKey: "phonePub", PrivateKey: "phonePriv",
		AddressCidr: "10.13.0.9/32", AllowedIps: "10.13.0.0/24", Keepalive: 25,
		PresharedKey: psk,
	}
	if err := database.DB.Create(&c).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}
	return c
}

// reload reads the client row back, so assertions see what is actually
// stored rather than a stale in-memory struct.
func reloadClient(t *testing.T, id uint) domain.Client {
	t.Helper()
	var c domain.Client
	if err := database.DB.First(&c, id).Error; err != nil {
		t.Fatalf("reload client %d: %v", id, err)
	}
	return c
}

// Generate on a client with no PSK stores a real 32-byte key and stamps
// psk_changed_at — the timestamp is what the UI uses to warn that the
// already-distributed config is now stale.
func TestSetClientPresharedKey_GenerateStoresKeyAndTimestamp(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg13", "10.13.0.1/24", 51830)
	c := seedPskClient(t, srv.ID, nil)
	stubClientPsk(t, pskA, nil)

	if _, err := SetClientPresharedKey(c.ID, srv.ID, PskActionGenerate); err != nil {
		t.Fatalf("generate: %v", err)
	}

	got := reloadClient(t, c.ID)
	if got.PresharedKey == nil {
		t.Fatal("PresharedKey is nil after generate")
	}
	if *got.PresharedKey != pskA {
		t.Fatalf("stored %q, want %q", *got.PresharedKey, pskA)
	}
	raw, err := base64.StdEncoding.DecodeString(*got.PresharedKey)
	if err != nil || len(raw) != 32 {
		t.Fatalf("stored key is not 32-byte base64: %q (err=%v)", *got.PresharedKey, err)
	}
	if got.PskChangedAt.IsZero() {
		t.Fatal("psk_changed_at not stamped on generate")
	}
	// the rest of the row is untouched
	if got.Name != "phone" || got.AddressCidr != "10.13.0.9/32" || got.Keepalive != 25 {
		t.Fatalf("generate touched unrelated fields: %+v", got)
	}
}

// Off clears the column back to NULL. NULL, not an empty string: the
// render path keys off HasPresharedKey(), and an empty string would emit
// a "PresharedKey = " line with no value.
func TestSetClientPresharedKey_OffClearsToNull(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg13", "10.13.0.1/24", 51830)
	c := seedPskClient(t, srv.ID, ptr(pskA))
	stubClientPsk(t, pskB, nil)

	if _, err := SetClientPresharedKey(c.ID, srv.ID, PskActionOff); err != nil {
		t.Fatalf("off: %v", err)
	}

	got := reloadClient(t, c.ID)
	if got.PresharedKey != nil {
		t.Fatalf("PresharedKey = %q, want NULL", *got.PresharedKey)
	}
	if got.HasPresharedKey() {
		t.Fatal("HasPresharedKey() still true after off")
	}
	if got.PskChangedAt.IsZero() {
		t.Fatal("psk_changed_at not stamped on off (the device must be told to re-import)")
	}
}

// Regenerate produces a DIFFERENT key. A regenerate that returned the same
// value would be a silent no-op on a client whose key was compromised.
func TestSetClientPresharedKey_RegenerateChangesValue(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg13", "10.13.0.1/24", 51830)
	c := seedPskClient(t, srv.ID, ptr(pskA))

	stubClientPsk(t, pskB, nil)

	if _, err := SetClientPresharedKey(c.ID, srv.ID, PskActionGenerate); err != nil {
		t.Fatalf("generate: %v", err)
	}
	got := reloadClient(t, c.ID)
	if got.PresharedKey == nil || *got.PresharedKey == pskA {
		t.Fatalf("regenerate did not change the value: %v", got.PresharedKey)
	}
	if *got.PresharedKey != pskB {
		t.Fatalf("stored %q, want %q", *got.PresharedKey, pskB)
	}
}

// An unknown action must be refused BEFORE anything is written, so a typo
// cannot silently clear a client's PSK.
func TestSetClientPresharedKey_UnknownActionWritesNothing(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg13", "10.13.0.1/24", 51830)
	c := seedPskClient(t, srv.ID, ptr(pskA))
	stubClientPsk(t, pskB, nil)

	_, err := SetClientPresharedKey(c.ID, srv.ID, PskAction("enable"))
	if err == nil {
		t.Fatal("unknown action must error")
	}

	got := reloadClient(t, c.ID)
	if got.PresharedKey == nil || *got.PresharedKey != pskA {
		t.Fatalf("unknown action modified the row: %v", got.PresharedKey)
	}
}

// A generation failure writes nothing: a half-generated or empty PSK must
// never land in the row.
func TestSetClientPresharedKey_GenerateFailureWritesNothing(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg13", "10.13.0.1/24", 51830)
	c := seedPskClient(t, srv.ID, nil)
	stubClientPsk(t, "", errors.New("rand broken"))

	_, err := SetClientPresharedKey(c.ID, srv.ID, PskActionGenerate)
	if err == nil {
		t.Fatal("generation failure must surface")
	}

	got := reloadClient(t, c.ID)
	if got.PresharedKey != nil {
		t.Fatalf("failed generate stored %q", *got.PresharedKey)
	}
}

// A client ID that belongs to ANOTHER server must not be mutated: the
// repository write is scoped to (id, server_id), so this reports not-found.
// Without that scoping, a mismatched serverId would edit a stranger's key.
func TestSetClientPresharedKey_WrongServerRefused(t *testing.T) {
	testutil.NewTestDB(t)
	srvA := seedUtilServer(t, "wg13", "10.13.0.1/24", 51830)
	srvB := seedUtilServer(t, "wg14", "10.14.0.1/24", 51831)
	victim := seedPskClient(t, srvB.ID, ptr(pskA))
	stubClientPsk(t, pskB, nil)

	_, err := SetClientPresharedKey(victim.ID, srvA.ID, PskActionOff)
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("err=%v, want ErrRecordNotFound", err)
	}

	got := reloadClient(t, victim.ID)
	if got.PresharedKey == nil || *got.PresharedKey != pskA {
		t.Fatalf("cross-server call mutated the row: %v", got.PresharedKey)
	}
}

// A foreign-owned server is refused the same way the other client mutation
// endpoints refuse it (#37), so a second nullGuard instance cannot touch
// this server's keys.
func TestSetClientPresharedKey_ForeignOwnerRefused(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg13", "10.13.0.1/24", 51830)
	other := "some-other-instance"
	database.DB.Model(&domain.Server{}).Where("id = ?", srv.ID).
		Update("hosted_on", &other)
	c := seedPskClient(t, srv.ID, nil)
	stubClientPsk(t, pskB, nil)

	_, err := SetClientPresharedKey(c.ID, srv.ID, PskActionGenerate)
	if !errors.Is(err, serverservice.ErrServerOwnedByOtherInstance) {
		t.Fatalf("err=%v, want ErrServerOwnedByOtherInstance", err)
	}
	got := reloadClient(t, c.ID)
	if got.PresharedKey != nil {
		t.Fatalf("foreign owner mutated the row: %q", *got.PresharedKey)
	}
}

// The PSK value must never leave through the list endpoint: RawClientData
// carries a boolean only. (#44 decision: the value stays in the DB and
// the generated conf; the UI shows whether one is set.)
func TestClientListExposesPskAsBooleanOnly(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg13", "10.13.0.1/24", 51830)
	c := seedPskClient(t, srv.ID, ptr(pskA))
	stubClientPsk(t, pskB, nil)
	if _, err := SetClientPresharedKey(c.ID, srv.ID, PskActionGenerate); err != nil {
		t.Fatalf("generate: %v", err)
	}

	clients, err := repository.FetchServerClientsList(srv)
	if err != nil {
		t.Fatalf("fetch clients: %v", err)
	}
	raw := MapClientsToRawData(clients, nil)
	if len(raw) == 0 {
		t.Fatal("no client data produced")
	}
	if !raw[0].PresharedKeyEnabled {
		t.Fatal("PresharedKeyEnabled = false for a client that has a PSK")
	}

	// marshal exactly what the endpoint would send and look for the value
	payload, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(payload)
	if strings.Contains(s, pskA) || strings.Contains(s, pskB) {
		t.Fatalf("PSK value leaked into the list response: %s", s)
	}
	if !strings.Contains(s, "presharedKeyEnabled") {
		t.Fatalf("list response missing presharedKeyEnabled: %s", s)
	}
}

// Clearing a PSK on a client that never had one is a no-op: nothing is
// written and psk_changed_at is NOT stamped. Otherwise the UI would cry
// "redistribute config" for 24h and the operator would be told to
// re-import a config that never changed.
func TestSetClientPresharedKey_OffWhenAlreadyOffIsNoOp(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg13", "10.13.0.1/24", 51830)
	c := seedPskClient(t, srv.ID, nil) // no PSK
	stubClientPsk(t, pskB, nil)

	changed, err := SetClientPresharedKey(c.ID, srv.ID, PskActionOff)
	if err != nil {
		t.Fatalf("off on a client with no PSK should succeed as a no-op: %v", err)
	}
	if changed {
		t.Fatal("changed = true for a clear that had nothing to clear")
	}

	got := reloadClient(t, c.ID)
	if got.PskChangedAt != nil {
		t.Fatalf("psk_changed_at stamped (%v) for a no-op clear", got.PskChangedAt)
	}
	if got.PresharedKey != nil {
		t.Fatalf("PresharedKey = %q, want NULL", *got.PresharedKey)
	}
}

// The same clear on a client that DOES have a key must report the change,
// so the two cases above are actually distinguished and not both no-ops.
func TestSetClientPresharedKey_OffWhenSetReportsChange(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg13", "10.13.0.1/24", 51830)
	c := seedPskClient(t, srv.ID, ptr(pskA))

	changed, err := SetClientPresharedKey(c.ID, srv.ID, PskActionOff)
	if err != nil {
		t.Fatalf("off: %v", err)
	}
	if !changed {
		t.Fatal("changed = false for a clear that removed a real key")
	}
	got := reloadClient(t, c.ID)
	if got.PresharedKey != nil || got.PskChangedAt == nil {
		t.Fatalf("clear did not take: psk=%v at=%v", got.PresharedKey, got.PskChangedAt)
	}
}

// An unknown client is still an error, not a silent no-op: the existence
// check that separates "already off" from "not found" must not swallow
// a genuinely missing row.
func TestSetClientPresharedKey_UnknownClientStillNotFound(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg13", "10.13.0.1/24", 51830)
	_, err := SetClientPresharedKey(99999, srv.ID, PskActionOff)
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("err=%v, want ErrRecordNotFound", err)
	}
}

// An edit saved from a row read before a PSK change must not write the
// stale PSK back: UpdateClient does a whole-row Save, so the PSK columns
// are omitted from it.
func TestUpdateClient_DoesNotClobberPsk(t *testing.T) {
	testutil.NewTestDB(t)
	srv := seedUtilServer(t, "wg13", "10.13.0.1/24", 51830)
	c := seedPskClient(t, srv.ID, nil)
	stale := reloadClient(t, c.ID) // edit form opened: no PSK yet

	stubClientPsk(t, pskA, nil)
	if _, err := SetClientPresharedKey(c.ID, srv.ID, PskActionGenerate); err != nil {
		t.Fatalf("generate: %v", err)
	}

	edited := stale
	edited.Name = "phone-renamed"
	if err := UpdateClient(&stale, edited); err != nil {
		t.Fatalf("update: %v", err)
	}

	got := reloadClient(t, c.ID)
	if got.Name != "phone-renamed" {
		t.Fatalf("name not updated: %q", got.Name)
	}
	if !got.HasPresharedKey() || *got.PresharedKey != pskA {
		t.Fatal("UpdateClient wrote a stale PSK back over the generated one")
	}
	if got.PskChangedAt == nil {
		t.Fatal("UpdateClient cleared psk_changed_at")
	}
}
