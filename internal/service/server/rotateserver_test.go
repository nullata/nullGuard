// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/database"
)

// Server key rotation (#39): new keypair committed with a scoped UPDATE
// under the per-interface lock; a running interface is restarted with it,
// a stopped one only gets its on-disk conf rewritten; failures before the
// write leave the row untouched, failures after it are reported as
// "rotated but apply failed" so the operator knows the keys DID change.

func stubServerKeys(t *testing.T, priv, pub string, err error) {
	t.Helper()
	orig := generateServerKeys
	generateServerKeys = func(string) (string, string, error) {
		// wg output ends in a newline: the service must trim it
		return priv + "\n", pub + "\n", err
	}
	t.Cleanup(func() { generateServerKeys = orig })
}

func reloadServer(t *testing.T, id uint) domain.Server {
	t.Helper()
	var s domain.Server
	if err := database.DB.First(&s, id).Error; err != nil {
		t.Fatalf("reload server: %v", err)
	}
	return s
}

func readConf(t *testing.T, iface string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(os.Getenv("WG_SERVER_CONF_PATH"), iface+".conf"))
	if err != nil {
		t.Fatalf("read conf: %v", err)
	}
	return string(data)
}

func TestRotateServerKeys_RunningServerRestartsWithNewKey(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubServerKeys(t, "newSrvPriv", "newSrvPub", nil)

	srv := testServer("wg9")
	createServerRow(t, &srv)
	seedClient(t, srv.ID, "a", "aPub", "10.240.0.7/32", nil)
	seedDisabledClient(t, srv.ID, "b", "bPub", "10.240.0.8/32", nil)

	res, err := RotateServerKeysLocked(srv)
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if !res.Restarted {
		t.Fatal("running server not restarted")
	}
	if res.Clients != 2 {
		t.Fatalf("Clients=%d, want 2 (disabled clients need a new config too)", res.Clients)
	}

	got := reloadServer(t, srv.ID)
	if got.PrivateKey != "newSrvPriv" || got.PublicKey != "newSrvPub" {
		t.Fatalf("keys not swapped (or not trimmed): %q / %q", got.PrivateKey, got.PublicKey)
	}
	if got.KeyRotatedAt == nil {
		t.Fatal("KeyRotatedAt not stamped")
	}
	// only the keys changed
	if got.Address != srv.Address || got.Port != srv.Port || got.InterfaceName != srv.InterfaceName || got.WANAddress != srv.WANAddress {
		t.Fatalf("rotation changed more than the keys: %+v", got)
	}

	if f.countOf("down", "wg9") != 1 || f.countOf("up", "wg9") != 1 {
		t.Fatalf("want exactly one down+up, seq: %v", f.sequence())
	}
	conf := readConf(t, "wg9")
	if !strings.Contains(conf, "PrivateKey = newSrvPriv") || strings.Contains(conf, srv.PrivateKey) {
		t.Fatalf("restarted conf does not carry the new key:\n%s", conf)
	}
	// peers survive the rotation (disabled one stays out)
	if !strings.Contains(conf, "PublicKey = aPub") || strings.Contains(conf, "bPub") {
		t.Fatalf("peer set changed by a server key rotation:\n%s", conf)
	}
}

func TestRotateServerKeys_StoppedServerRewritesConfOnly(t *testing.T) {
	f := setupExecTest(t)
	stubServerKeys(t, "newSrvPriv", "newSrvPub", nil)

	srv := testServer("wg9")
	createServerRow(t, &srv)

	res, err := RotateServerKeysLocked(srv)
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if res.Restarted {
		t.Fatal("stopped server reported as restarted")
	}
	if seq := f.sequence(); len(seq) != 0 {
		t.Fatalf("stopped server: want no wg-quick calls, got %v", seq)
	}
	if conf := readConf(t, "wg9"); !strings.Contains(conf, "PrivateKey = newSrvPriv") {
		t.Fatalf("on-disk conf not rewritten with the new key:\n%s", conf)
	}
	if got := reloadServer(t, srv.ID); got.PrivateKey != "newSrvPriv" {
		t.Fatalf("keys not saved: %q", got.PrivateKey)
	}
}

func TestRotateServerKeys_KeygenFailureWritesNothing(t *testing.T) {
	cases := []struct {
		name      string
		priv, pub string
		err       error
	}{
		{"error", "", "", errors.New("wg missing")},
		{"empty key", "", "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := setupExecTest(t)
			f.setActive("wg9")
			stubServerKeys(t, tc.priv, tc.pub, tc.err)

			srv := testServer("wg9")
			createServerRow(t, &srv)

			if _, err := RotateServerKeysLocked(srv); err == nil {
				t.Fatal("want an error")
			}
			got := reloadServer(t, srv.ID)
			if got.PrivateKey != srv.PrivateKey || got.KeyRotatedAt != nil {
				t.Fatalf("row changed despite keygen failure: %+v", got)
			}
			if seq := f.sequence(); len(seq) != 0 {
				t.Fatalf("interface touched despite keygen failure: %v", seq)
			}
		})
	}
}

// The keys are committed before the restart; if the restart fails the
// caller must learn that the rotation STANDS (old configs are already
// dead), not that nothing happened.
func TestRotateServerKeys_RestartFailureReportsRotated(t *testing.T) {
	setupExecTest(t).setActive("wg9")
	stubServerKeys(t, "newSrvPriv", "newSrvPub", nil)
	inner := execWgQuick
	execWgQuick = func(args ...string) (string, error) {
		if args[0] == "up" {
			return "RTNETLINK answers: Address already in use", errors.New("exit status 1")
		}
		return inner(args...)
	}

	srv := testServer("wg9")
	createServerRow(t, &srv)

	_, err := RotateServerKeysLocked(srv)
	var applyErr *ErrServerKeysRotatedApplyFailed
	if !errors.As(err, &applyErr) {
		t.Fatalf("want ErrServerKeysRotatedApplyFailed, got %v", err)
	}
	if got := reloadServer(t, srv.ID); got.PrivateKey != "newSrvPriv" {
		t.Fatalf("keys should be saved even though the restart failed: %q", got.PrivateKey)
	}
}

func TestRotateServerKeys_ForeignOwnedRefused(t *testing.T) {
	f := setupExecTest(t)
	identity(t, "host-a")
	f.setActive("wg9")
	stubServerKeys(t, "newSrvPriv", "newSrvPub", nil)

	srv := testServer("wg9")
	srv.HostedOn = owned("host-b")
	createServerRow(t, &srv)

	if _, err := RotateServerKeysLocked(srv); !errors.Is(err, ErrServerOwnedByOtherInstance) {
		t.Fatalf("want ErrServerOwnedByOtherInstance, got %v", err)
	}
	if got := reloadServer(t, srv.ID); got.PrivateKey != srv.PrivateKey {
		t.Fatal("foreign-owned server was rotated")
	}
	if seq := f.sequence(); len(seq) != 0 {
		t.Fatalf("foreign-owned interface touched: %v", seq)
	}
}

// The handler's copy of the row predates the lock: if the row was claimed
// by another instance in between, the in-lock re-assert must refuse.
func TestRotateServerKeys_OwnerChangedBeforeLockRefused(t *testing.T) {
	setupExecTest(t)
	identity(t, "host-a")
	stubServerKeys(t, "newSrvPriv", "newSrvPub", nil)

	srv := testServer("wg9")
	createServerRow(t, &srv) // unclaimed: the outer assert passes
	if err := database.DB.Model(&domain.Server{}).Where("id = ?", srv.ID).
		Update("hosted_on", "host-b").Error; err != nil {
		t.Fatalf("claim: %v", err)
	}

	if _, err := RotateServerKeysLocked(srv); !errors.Is(err, ErrServerOwnedByOtherInstance) {
		t.Fatalf("want ErrServerOwnedByOtherInstance, got %v", err)
	}
	if got := reloadServer(t, srv.ID); got.PrivateKey != srv.PrivateKey {
		t.Fatal("row claimed by another instance was rotated")
	}
}
