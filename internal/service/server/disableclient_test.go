// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/database"
)

// Tests for enable/disable clients (#2): disabled clients must be absent
// from the syncconf payload AND the on-disk conf (absent == removed, so a
// disable drops the live peer without touching anyone else's tunnel),
// must stay in the DB with their row/keys/IP, and a disable of a peer
// with routed (out-of-subnet) LANs must take the full-restart path. The
// toggle applies even when AutoRestart is off (revoke never waits).

// seedDisabledClient seeds a client then soft-disables it the same way
// the toggle does (single-column update).
func seedDisabledClient(t *testing.T, srvID uint, name, pubkey, addr string, exposedLans *string) {
	t.Helper()
	seedClient(t, srvID, name, pubkey, addr, exposedLans)
	now := time.Now()
	if err := database.DB.Model(&domain.Client{}).
		Where("public_key = ?", pubkey).
		Update("disabled_at", &now).Error; err != nil {
		t.Fatalf("disable client %s: %v", name, err)
	}
}

// (1) peersForConf is the single filter used by both conf call sites.
func TestPeersForConf(t *testing.T) {
	now := time.Now()
	in := []domain.Client{
		{Name: "on", PublicKey: "onPub"},
		{Name: "off", PublicKey: "offPub", DisabledAt: &now},
		{Name: "on2", PublicKey: "on2Pub"},
	}

	got := peersForConf(in)
	if len(got) != 2 {
		t.Fatalf("want 2 peers, got %d: %+v", len(got), got)
	}
	for _, c := range got {
		if c.IsDisabled() {
			t.Fatalf("disabled client %s survived the filter", c.Name)
		}
	}
	// input slice must not be mutated in place (callers keep the full
	// list for other uses in future)
	if len(in) != 3 {
		t.Fatalf("peersForConf mutated its input: %d entries left", len(in))
	}
}

// (2) Disable path: the disabled peer is gone from BOTH the syncconf
// payload and the on-disk conf, and every remaining peer survives the
// sync (syncconf removes anything absent — an over-eager omission would
// kick live users).
func TestApplyClientChanges_DisabledPeerLeavesPayloadOthersStay(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDump(map[string][]string{
		"offPub":    {"10.240.0.7/32"},
		"keepPub1":  {"10.240.0.8/32"},
		"keepPub2":  {"10.240.0.9/32"},
	}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = true
	createServerRow(t, &srv)
	seedDisabledClient(t, srv.ID, "off", "offPub", "10.240.0.7/32", nil)
	seedClient(t, srv.ID, "k1", "keepPub1", "10.240.0.8/32", nil)
	seedClient(t, srv.ID, "k2", "keepPub2", "10.240.0.9/32", nil)

	result, err := ApplyClientChanges(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplySynced {
		t.Fatalf("result=%v, want ApplySynced", result)
	}

	payload := f.lastSyncPayload("wg9")
	if strings.Contains(payload, "offPub") {
		t.Fatalf("disabled peer still in syncconf payload (it stays live on the interface):\n%s", payload)
	}
	for _, pub := range []string{"keepPub1", "keepPub2"} {
		if !strings.Contains(payload, "PublicKey = "+pub) {
			t.Fatalf("payload lost surviving peer %s (wg would drop its tunnel):\n%s", pub, payload)
		}
	}
	if n := strings.Count(payload, "[Peer]"); n != 2 {
		t.Fatalf("payload has %d peers, want 2 (== enabled DB count):\n%s", n, payload)
	}

	// on-disk conf must agree (next wg-quick start must not re-add the
	// disabled peer)
	data, err := os.ReadFile(filepath.Join(os.Getenv("WG_SERVER_CONF_PATH"), "wg9.conf"))
	if err != nil {
		t.Fatalf("conf not regenerated: %v", err)
	}
	if strings.Contains(string(data), "offPub") {
		t.Fatalf("on-disk conf still contains disabled peer:\n%s", data)
	}

	// the row survives with its keys/IP — disable is not delete
	var got domain.Client
	if err := database.DB.Where("public_key = ?", "offPub").First(&got).Error; err != nil {
		t.Fatalf("disabled client row must survive: %v", err)
	}
	if got.PrivateKey == "" || got.AddressCidr != "10.240.0.7/32" {
		t.Fatalf("disabled client lost keys/address: %+v", got)
	}
}

// (3) A disabled peer with a routed (out-of-subnet) exposed LAN: removing
// it changes the set of CIDRs wg-quick installed explicit routes for, so
// the apply must take the full-restart path (syncconf never deletes
// kernel routes, which would leave traffic black-holing into a dead peer).
func TestApplyClientChanges_DisabledRoutedLanFallsBackToRestart(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	// live side still has the disabled peer's LAN route installed
	stubLiveDump(t, liveDump(map[string][]string{
		"offPub":   {"10.240.0.7/32", "192.168.5.0/24"},
		"keepPub1": {"10.240.0.8/32"},
	}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = true
	createServerRow(t, &srv)
	seedDisabledClient(t, srv.ID, "off", "offPub", "10.240.0.7/32", strPtr("192.168.5.0/24"))
	seedClient(t, srv.ID, "k1", "keepPub1", "10.240.0.8/32", nil)

	result, err := ApplyClientChanges(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplyRestarted {
		t.Fatalf("result=%v, want ApplyRestarted (routed LAN removal needs wg-quick)", result)
	}
	if n := f.countOf("down", "wg9") + f.countOf("up", "wg9"); n == 0 {
		t.Fatalf("expected a wg-quick bounce for the route change, got %d (seq: %v)", n, f.sequence())
	}
	// and the regenerated conf still must not carry the disabled peer
	if n := f.countOf("sync", "wg9"); n != 0 {
		t.Fatalf("restart path must not also syncconf, got %d (seq: %v)", n, f.sequence())
	}
}

// (4) Forced apply (the disable toggle): flag OFF must still sync a
// running interface — revoking access is not gated on AutoRestart.
// Compare against (5), the non-forced path, which stays ApplyNone.
func TestApplyClientChangesForced_FlagOffStillSyncs(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDump(map[string][]string{
		"offPub":   {"10.240.0.7/32"},
		"keepPub1": {"10.240.0.8/32"},
	}), nil)

	srv := testServer("wg9") // AutoRestart false
	createServerRow(t, &srv)
	seedDisabledClient(t, srv.ID, "off", "offPub", "10.240.0.7/32", nil)
	seedClient(t, srv.ID, "k1", "keepPub1", "10.240.0.8/32", nil)

	result, err := ApplyClientChangesForced(int(srv.ID))
	if err != nil {
		t.Fatalf("forced apply: %v", err)
	}
	if result != ApplySynced {
		t.Fatalf("result=%v with AutoRestart off, want ApplySynced (revoke must not wait)", result)
	}
	if n := f.countOf("sync", "wg9"); n != 1 {
		t.Fatalf("expected exactly one syncconf, got %d (seq: %v)", n, f.sequence())
	}
	payload := f.lastSyncPayload("wg9")
	if strings.Contains(payload, "offPub") {
		t.Fatalf("disabled peer still in forced-apply payload:\n%s", payload)
	}
}

// (5) Non-forced path keeps the flag contract: flag off -> ApplyNone,
// zero exec (routine changes still batch for the next restart).
func TestApplyClientChanges_FlagOffStillApplyNone(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDump(map[string][]string{"offPub": {"10.240.0.7/32"}}), nil)

	srv := testServer("wg9") // AutoRestart false
	createServerRow(t, &srv)
	seedDisabledClient(t, srv.ID, "off", "offPub", "10.240.0.7/32", nil)

	result, err := ApplyClientChanges(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplyNone {
		t.Fatalf("result=%v with AutoRestart off, want ApplyNone", result)
	}
	if len(f.sequence()) != 0 {
		t.Fatalf("no exec expected with flag off, got %v", f.sequence())
	}
}

// (6) Re-enable lands live too: after clearing disabled_at the peer must
// be back in the payload.
func TestApplyClientChangesForced_ReEnabledPeerReturnsToPayload(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDump(map[string][]string{"keepPub1": {"10.240.0.8/32"}}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = true
	createServerRow(t, &srv)
	seedDisabledClient(t, srv.ID, "back", "backPub", "10.240.0.7/32", nil)
	// the toggle-back: clear disabled_at exactly like SetClientDisabled(nil)
	if err := database.DB.Model(&domain.Client{}).
		Where("public_key = ?", "backPub").Update("disabled_at", nil).Error; err != nil {
		t.Fatalf("clear disabled_at: %v", err)
	}

	result, err := ApplyClientChangesForced(int(srv.ID))
	if err != nil {
		t.Fatalf("forced apply: %v", err)
	}
	if result != ApplySynced {
		t.Fatalf("result=%v, want ApplySynced", result)
	}
	payload := f.lastSyncPayload("wg9")
	if !strings.Contains(payload, "PublicKey = backPub") {
		t.Fatalf("re-enabled peer missing from payload:\n%s", payload)
	}
}

// (7) Forced toggle on a STOPPED interface: the DB change is committed and
// the on-disk conf is brought in step with it, so an out-of-band
// `wg-quick up` cannot re-admit the revoked peer. (App-driven starts
// regenerate anyway; this closes the systemd/manual-start door.)
func TestApplyClientChangesForced_StoppedServerRewritesConf(t *testing.T) {
	f := setupExecTest(t)
	// interface NOT in the active list
	f.setActive("")
	dumpCalls := stubLiveDump(t, liveDump(map[string][]string{}), nil)

	srv := testServer("wg9") // AutoRestart false, interface stopped
	createServerRow(t, &srv)
	seedDisabledClient(t, srv.ID, "off", "offPub", "10.240.0.7/32", nil)

	result, err := ApplyClientChangesForced(int(srv.ID))
	if err != nil {
		t.Fatalf("forced apply: %v", err)
	}
	if result != ApplyNone {
		t.Fatalf("result=%v on a stopped interface, want ApplyNone", result)
	}
	if len(f.sequence()) != 0 {
		t.Fatalf("no exec expected on a stopped interface, got %v", f.sequence())
	}
	if dumpCalls() != 0 {
		t.Fatalf("no peer read expected on a stopped interface, got %d", dumpCalls())
	}

	data, err := os.ReadFile(filepath.Join(os.Getenv("WG_SERVER_CONF_PATH"), "wg9.conf"))
	if err != nil {
		t.Fatalf("conf not regenerated on the forced path: %v", err)
	}
	if strings.Contains(string(data), "offPub") {
		t.Fatalf("on-disk conf still contains the disabled peer (out-of-band wg-quick up would re-admit it):\n%s", data)
	}
}

func strPtr(s string) *string { return &s }
