// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/database"
)

// Client key rotation (#39), apply side: after the key columns change, the
// forced apply must drop the OLD public key from both the syncconf payload
// and the on-disk conf (that removal is the revocation), add the new one,
// keep every other peer, and not bounce the interface. Runs with
// AutoRestart off: rotation, like disable, never waits for the flag.
func TestApplyClientChangesForced_RotatedKeyReplacesOldPeer(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDump(map[string][]string{
		"oldPub":  {"10.240.0.7/32"},
		"keepPub": {"10.240.0.8/32"},
	}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = false
	createServerRow(t, &srv)
	seedClient(t, srv.ID, "phone", "oldPub", "10.240.0.7/32", nil)
	seedClient(t, srv.ID, "keep", "keepPub", "10.240.0.8/32", nil)

	// what RotateClientKeys writes (column-scoped key swap, same row)
	if err := database.DB.Model(&domain.Client{}).Where("public_key = ?", "oldPub").
		Updates(map[string]interface{}{"public_key": "newPub", "private_key": "newPriv"}).Error; err != nil {
		t.Fatalf("rotate row: %v", err)
	}

	result, err := ApplyClientChangesForced(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplySynced {
		t.Fatalf("result=%v, want ApplySynced (a same-IP key swap needs no route change)", result)
	}
	if n := f.countOf("down", "wg9") + f.countOf("up", "wg9"); n != 0 {
		t.Fatalf("rotation must not bounce other tunnels, got %d wg-quick calls (seq: %v)", n, f.sequence())
	}

	payload := f.lastSyncPayload("wg9")
	data, err := os.ReadFile(filepath.Join(os.Getenv("WG_SERVER_CONF_PATH"), "wg9.conf"))
	if err != nil {
		t.Fatalf("conf not regenerated: %v", err)
	}
	for where, conf := range map[string]string{"syncconf payload": payload, "on-disk conf": string(data)} {
		if strings.Contains(conf, "oldPub") {
			t.Fatalf("%s still lists the old key (not revoked):\n%s", where, conf)
		}
		if !strings.Contains(conf, "PublicKey = newPub") {
			t.Fatalf("%s missing the new key:\n%s", where, conf)
		}
		if !strings.Contains(conf, "PublicKey = keepPub") {
			t.Fatalf("%s dropped an unrelated peer:\n%s", where, conf)
		}
	}
}

// A stopped interface: nothing to sync, but the forced path still rewrites
// the on-disk conf so an out-of-band `wg-quick up` cannot load the old key.
func TestApplyClientChangesForced_RotationOnStoppedServerRewritesConfOnly(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("")

	srv := testServer("wg9")
	createServerRow(t, &srv)
	seedClient(t, srv.ID, "phone", "newPub", "10.240.0.7/32", nil)

	result, err := ApplyClientChangesForced(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplyNone {
		t.Fatalf("result=%v, want ApplyNone", result)
	}
	if n := len(f.sequence()); n != 0 {
		t.Fatalf("stopped server: want no exec calls, got %v", f.sequence())
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv("WG_SERVER_CONF_PATH"), "wg9.conf"))
	if err != nil || !strings.Contains(string(data), "PublicKey = newPub") {
		t.Fatalf("on-disk conf not rewritten with the new key (err=%v):\n%s", err, data)
	}
}
