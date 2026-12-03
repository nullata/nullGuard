// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/database"
)

// Tests for the live-peer-sync feature: ApplyClientChanges must apply
// client create/update/delete to a running interface with `wg syncconf`
// (no dropped tunnels), fall back to the full wg-quick restart when the
// change affects kernel routes (exposedLans) or the peer picture can't be
// read, and never touch a stopped or flag-off server.

// seedClient inserts a client row for the given server.
func seedClient(t *testing.T, srvID uint, name, pubkey, addr string, exposedLans *string) {
	t.Helper()
	c := domain.Client{
		ServerID:    srvID,
		Name:        name,
		PublicKey:   pubkey,
		PrivateKey:  "cpriv" + pubkey,
		AddressCidr: addr,
		AllowedIps:  addr,
		Keepalive:   0,
		ExposedLans: exposedLans,
	}
	if err := database.DB.Create(&c).Error; err != nil {
		t.Fatalf("seed client %s: %v", name, err)
	}
}

// Real `wg show <iface> dump` shape (verified against wireguard-tools
// v1.0.20250521): one 4-field interface row (private key, public key, listen
// port, fwmark), then one 8-field row per peer (public key, preshared key,
// endpoint, allowed ips, latest handshake, rx, tx, persistent keepalive).
// No header rows. Allowed IPs are COMMA-separated with no spaces.
const dumpIfaceRow = "aAAACAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\tpubkey\t51820\toff"

// dumpPeerRow renders one peer row exactly as wg prints it.
func dumpPeerRow(pub string, cidrs []string) string {
	ips := strings.Join(cidrs, ",")
	if ips == "" {
		ips = "(none)"
	}
	return fmt.Sprintf("%s\t(none)\t(none)\t%s\t0\t0\t0\toff", pub, ips)
}

// liveDump builds a real-shape dump from pubkey -> allowed CIDR entries.
func liveDump(entries map[string][]string) string {
	lines := []string{dumpIfaceRow}
	for pub, cidrs := range entries {
		lines = append(lines, dumpPeerRow(pub, cidrs))
	}
	return strings.Join(lines, "\n") + "\n"
}

// stubLiveDump installs a fake dump for the apply path and counts calls.
func stubLiveDump(t *testing.T, stdout string, err error) func() int {
	t.Helper()
	orig := execWgShowDump
	calls := 0
	execWgShowDump = func(string) (string, error) {
		calls++
		return stdout, err
	}
	t.Cleanup(func() { execWgShowDump = orig })
	return func() int { return calls }
}

// (a) Running server, auto-apply on: create path syncs once, never bounces.
// Mutation check: reverting ApplyClientChanges to the old restartServer
// bounce fails the zero-wg-quick assertions.
func TestApplyClientChanges_RunningServerSyncsWithoutBounce(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	dumpCalls := stubLiveDump(t, liveDump(map[string][]string{
		"keepPub": {"10.240.0.7/32"},
	}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = true
	createServerRow(t, &srv)
	seedClient(t, srv.ID, "keep", "keepPub", "10.240.0.7/32", nil)
	seedClient(t, srv.ID, "new", "newPub", "10.240.0.8/32", nil)

	result, err := ApplyClientChanges(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplySynced {
		t.Fatalf("result=%v, want ApplySynced", result)
	}

	if n := f.countOf("sync", "wg9"); n != 1 {
		t.Fatalf("expected exactly one syncconf, got %d (seq: %v)", n, f.sequence())
	}
	if n := f.countOf("down", "wg9") + f.countOf("up", "wg9"); n != 0 {
		t.Fatalf("live sync must not bounce the interface, got %d wg-quick calls (seq: %v)", n, f.sequence())
	}
	if dumpCalls() != 1 {
		t.Fatalf("expected one peer-read for route classification, got %d", dumpCalls())
	}

	payload := f.lastSyncPayload("wg9")
	if !strings.Contains(payload, "PublicKey = newPub") {
		t.Fatalf("syncconf payload missing the new peer:\n%s", payload)
	}
	if !strings.Contains(payload, "PublicKey = keepPub") {
		t.Fatalf("syncconf payload missing an existing peer (syncconf removes anything absent — this drops a live tunnel):\n%s", payload)
	}
	if n := strings.Count(payload, "[Peer]"); n != 2 {
		t.Fatalf("payload has %d peers, want 2 (== DB count):\n%s", n, payload)
	}

	// on-disk full conf regenerated in step (next restart sees same peers)
	data, err := os.ReadFile(filepath.Join(os.Getenv("WG_SERVER_CONF_PATH"), "wg9.conf"))
	if err != nil {
		t.Fatalf("conf not regenerated: %v", err)
	}
	if !strings.Contains(string(data), "PublicKey = newPub") || !strings.Contains(string(data), "Address = 10.240.0.1/24") {
		t.Fatalf("on-disk conf missing new peer or wg-quick keys:\n%s", data)
	}
}

// (b) Delete path: the removed peer must leave the payload; the remaining
// ones must stay (absent == removed by wg, so an accidental omission
// kicks a live user).
func TestApplyClientChanges_DeletedPeerLeavesPayloadOthersStay(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDump(map[string][]string{
		"gonePub":  {"10.240.0.7/32"},
		"keepPub1": {"10.240.0.8/32"},
		"keepPub2": {"10.240.0.9/32"},
	}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = true
	createServerRow(t, &srv)
	seedClient(t, srv.ID, "gone", "gonePub", "10.240.0.7/32", nil)
	seedClient(t, srv.ID, "k1", "keepPub1", "10.240.0.8/32", nil)
	seedClient(t, srv.ID, "k2", "keepPub2", "10.240.0.9/32", nil)
	// simulate the DB delete that precedes the apply call
	if err := database.DB.Where("public_key = ?", "gonePub").Delete(&domain.Client{}).Error; err != nil {
		t.Fatalf("delete client: %v", err)
	}

	result, err := ApplyClientChanges(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplySynced {
		t.Fatalf("result=%v, want ApplySynced", result)
	}

	payload := f.lastSyncPayload("wg9")
	if strings.Contains(payload, "gonePub") {
		t.Fatalf("deleted peer still in syncconf payload:\n%s", payload)
	}
	for _, pub := range []string{"keepPub1", "keepPub2"} {
		if !strings.Contains(payload, "PublicKey = "+pub) {
			t.Fatalf("payload lost a surviving peer %s (wg would drop its tunnel):\n%s", pub, payload)
		}
	}
}

// (c) Flag off: zero exec, applied=false. The operator batches changes for
// the next manual restart.
func TestApplyClientChanges_FlagOffNoExec(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	dumpCalls := stubLiveDump(t, liveDump(map[string][]string{}), nil)

	srv := testServer("wg9") // AutoRestart false
	createServerRow(t, &srv)
	seedClient(t, srv.ID, "c", "pub", "10.240.0.5/32", nil)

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
	if dumpCalls() != 0 {
		t.Fatal("no peer read expected with flag off")
	}
}

// (d) Interface down: nothing to apply, zero exec.
// Mutation check: dropping the in-lock IsServerActive check fails this
// (syncconf on a dead interface would fire and error).
func TestApplyClientChanges_InactiveNoExec(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("")
	stubLiveDump(t, liveDump(map[string][]string{}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = true
	createServerRow(t, &srv)
	seedClient(t, srv.ID, "c", "pub", "10.240.0.5/32", nil)

	result, err := ApplyClientChanges(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplyNone {
		t.Fatalf("result=%v for inactive interface, want ApplyNone", result)
	}
	if len(f.sequence()) != 0 {
		t.Fatalf("no exec expected when inactive, got %v", f.sequence())
	}
}

// (e) exposedLans change: out-of-subnet AllowedIPs appear (and, in the
// second case, disappear) — wg-quick owns those kernel routes, so the
// apply must bounce through the full restart instead of syncconf.
// Mutation check: removing the uncovered-CIDR classifier sends these down
// the syncconf path and the wg-quick assertions fail.
func TestApplyClientChanges_ExposedLanChangeFallsBackToRestart(t *testing.T) {
	t.Run("lan added", func(t *testing.T) {
		f := setupExecTest(t)
		f.setActive("wg9")
		stubLiveDump(t, liveDump(map[string][]string{
			"pub": {"10.240.0.5/32"},
		}), nil)

		srv := testServer("wg9")
		srv.AutoRestart = true
		createServerRow(t, &srv)
		lans := "192.168.5.0/24"
		seedClient(t, srv.ID, "c", "pub", "10.240.0.5/32", &lans)

		result, err := ApplyClientChanges(int(srv.ID))
		if err != nil {
			t.Fatalf("apply: %v", err)
		}
		if result != ApplyRestarted {
			t.Fatalf("route-affecting change: result=%v, want ApplyRestarted (bounce still applies the change)", result)
		}
		if n := f.countOf("sync", "wg9"); n != 0 {
			t.Fatalf("syncconf must not run when routes change, got %d (seq: %v)", n, f.sequence())
		}
		if n := f.countOf("down", "wg9"); n != 1 {
			t.Fatalf("expected one wg-quick down (full restart), got %d (seq: %v)", n, f.sequence())
		}
		if n := f.countOf("up", "wg9"); n != 1 {
			t.Fatalf("expected one wg-quick up (full restart), got %d (seq: %v)", n, f.sequence())
		}
	})

	t.Run("lan removed", func(t *testing.T) {
		f := setupExecTest(t)
		f.setActive("wg9")
		stubLiveDump(t, liveDump(map[string][]string{
			"pub": {"10.240.0.5/32", "192.168.5.0/24"},
		}), nil)

		srv := testServer("wg9")
		srv.AutoRestart = true
		createServerRow(t, &srv)
		seedClient(t, srv.ID, "c", "pub", "10.240.0.5/32", nil) // LAN gone in DB

		result, err := ApplyClientChanges(int(srv.ID))
		if err != nil {
			t.Fatalf("apply: %v", err)
		}
		if result != ApplyRestarted {
			t.Fatalf("route-affecting change: result=%v, want ApplyRestarted (bounce still applies the change)", result)
		}
		if n := f.countOf("sync", "wg9"); n != 0 {
			t.Fatalf("stale route removal must go through wg-quick, got %d syncconf (seq: %v)", n, f.sequence())
		}
		if n := f.countOf("down", "wg9"); n != 1 {
			t.Fatalf("expected full restart, got %d down calls (seq: %v)", n, f.sequence())
		}
	})
}

// uncoveredCidrs classification table — the safety boundary between
// syncconf and the bounce; wrong here strands or dups kernel routes.
func TestUncoveredCidrs(t *testing.T) {
	srv := testServer("wg9") // Address 10.240.0.1/24

	bad := testServer("wg9")
	bad.Address = "not-a-cidr"

	cases := []struct {
		name    string
		server  domain.Server
		allowed map[string][]string
		want    []string
	}{
		{"in-subnet /32 covered", srv, map[string][]string{"p": {"10.240.0.5/32"}}, nil},
		{"exposed lan uncovered", srv, map[string][]string{"p": {"10.240.0.5/32", "192.168.5.0/24"}}, []string{"192.168.5.0/24"}},
		{"subnet itself covered", srv, map[string][]string{"p": {"10.240.0.0/24"}}, nil},
		{"full tunnel uncovered", srv, map[string][]string{"p": {"0.0.0.0/0"}}, []string{"0.0.0.0/0"}},
		{"broader supernet uncovered", srv, map[string][]string{"p": {"10.0.0.0/8"}}, []string{"10.0.0.0/8"}},
		{"host-bits /32 in subnet covered", srv, map[string][]string{"p": {"10.240.0.200/32"}}, nil},
		{"ipv6 peer not covered by v4 subnet -> conservative", srv, map[string][]string{"p": {"fd00::5/128"}}, []string{"fd00::5/128"}},
		{"garbage treated uncovered", srv, map[string][]string{"p": {"not-a-cidr"}}, []string{"not-a-cidr"}},
		{"bad server address all uncovered", bad, map[string][]string{"p": {"10.240.0.5/32"}}, []string{"10.240.0.5/32"}},
		{"empty peers empty set", srv, map[string][]string{}, nil},
		// canonicalization: `wg show dump` prints masked CIDRs while the
		// DB keeps whatever the user typed; uncovered-set keys must be the
		// masked form on both sides or every apply would look different
		// and bounce forever
		{"host-bits lan canonicalizes to masked form", srv, map[string][]string{"p": {"192.168.5.1/24"}}, []string{"192.168.5.0/24"}},
		{"non-canonical IPv6 canonicalizes", srv, map[string][]string{"p": {"fd00:0:0:0::1/64"}}, []string{"fd00::/64"}},
		{"in-subnet host-bits stays covered", srv, map[string][]string{"p": {"10.240.0.5/24"}}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := uncoveredCidrs(tc.server, tc.allowed)
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", keysOf(got), tc.want)
			}
			for _, w := range tc.want {
				if !got[w] {
					t.Fatalf("missing %q: got %v, want %v", w, keysOf(got), tc.want)
				}
			}
		})
	}
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// peerAllowedIPsFromDump must parse the real dump shape (comma-separated
// allowed IPs, interface row skipped) and fail closed on malformed input:
// the caller treats the error as "restart instead of sync".
func TestPeerAllowedIPsFromDump(t *testing.T) {
	t.Run("real shape: comma-separated allowed ips, interface row skipped", func(t *testing.T) {
		stubLiveDump(t, liveDump(map[string][]string{
			"pub1": {"10.240.0.5/32"},
			"pub2": {"10.240.0.6/32", "192.168.5.0/24"},
		}), nil)
		got, err := peerAllowedIPsFromDump("wg9")
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("want 2 peers (interface row skipped): %+v", got)
		}
		// #24: a multi-CIDR peer must yield separate CIDRs, not one
		// unparseable "a,b" token
		if want := []string{"10.240.0.6/32", "192.168.5.0/24"}; strings.Join(got["pub2"], " ") != strings.Join(want, " ") {
			t.Fatalf("allowed ips mis-split: got %q, want %q", got["pub2"], want)
		}
	})
	t.Run("defensive header row is skipped", func(t *testing.T) {
		header := "public key\tpreshared key\tendpoint\tallowed ips\tlatest handshake\ttransfer-rx\ttransfer-tx\tpersistent keepalive"
		stubLiveDump(t, dumpIfaceRow+"\n"+header+"\n"+dumpPeerRow("pub", []string{"10.240.0.5/32"})+"\n", nil)
		got, err := peerAllowedIPsFromDump("wg9")
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if _, bad := got["public key"]; bad || len(got) != 1 {
			t.Fatalf("header parsed as a peer: %+v", got)
		}
	})
	t.Run("exec error propagates", func(t *testing.T) {
		stubLiveDump(t, "", errors.New("no such device"))
		if _, err := peerAllowedIPsFromDump("wg9"); err == nil {
			t.Fatal("exec failure must be an error, not an empty map")
		}
	})
	t.Run("malformed line errors", func(t *testing.T) {
		stubLiveDump(t, dumpIfaceRow+"\nshort\tline\n", nil)
		if _, err := peerAllowedIPsFromDump("wg9"); err == nil {
			t.Fatal("malformed dump line must fail closed")
		}
	})
	t.Run("(none) allowed-ips parses as empty list", func(t *testing.T) {
		// wg prints "(none)" when a peer has no AllowedIPs. Parsing it as
		// an unparseable CIDR would permanently differ from the desired
		// set and bounce every apply.
		stubLiveDump(t, liveDump(map[string][]string{"livePub": nil}), nil)
		got, err := peerAllowedIPsFromDump("wg9")
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if len(got) != 1 || len(got["livePub"]) != 0 {
			t.Fatalf(`"(none)" must be an empty list: %+v`, got)
		}
	})
}

// #24 regression: with an exposed-LAN client already live (multi-CIDR peer
// row, comma-separated in the dump), adding a plain in-subnet client changes
// no routes and must sync live. Before the fix the live LAN peer parsed as
// one unparseable "a,b" token and every apply bounced the interface.
func TestApplyClientChanges_ExistingExposedLanStillSyncs(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDump(map[string][]string{
		"lanPub": {"10.240.0.5/32", "192.168.5.0/24"},
	}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = true
	createServerRow(t, &srv)
	lans := "192.168.5.0/24"
	seedClient(t, srv.ID, "lan", "lanPub", "10.240.0.5/32", &lans)
	seedClient(t, srv.ID, "plain", "plainPub", "10.240.0.6/32", nil)

	result, err := ApplyClientChanges(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplySynced {
		t.Fatalf("result=%v, want ApplySynced (no route changed)", result)
	}
	if n := f.countOf("down", "wg9") + f.countOf("up", "wg9"); n != 0 {
		t.Fatalf("must not bounce, got %d wg-quick calls (seq: %v)", n, f.sequence())
	}
}

// Non-canonical DB CIDRs must not poison the classifier: the DB keeps
// `192.168.5.1/24` as typed while `wg show dump` prints the masked
// `192.168.5.0/24`. If the sets were keyed by raw strings they would
// always differ and every apply would silently bounce the interface.
func TestApplyClientChanges_NonCanonicalDbCidrStillSyncs(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDump(map[string][]string{"pub": {"10.240.0.5/32", "192.168.5.0/24"}}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = true
	createServerRow(t, &srv)
	lans := "192.168.5.1/24" // host bits set, as an operator would type it
	seedClient(t, srv.ID, "c", "pub", "10.240.0.5/32", &lans)

	result, err := ApplyClientChanges(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplySynced {
		t.Fatalf("result=%v, want ApplySynced (raw-vs-masked string mismatch must not bounce)", result)
	}
	if n := f.countOf("down", "wg9"); n != 0 {
		t.Fatalf("must not bounce, got %d wg-quick downs (seq: %v)", n, f.sequence())
	}
}

// The server row must be re-read INSIDE the lock: if an update-server
// (new port/keypair) completes between the apply's outer read and lock
// acquisition, the apply must use the fresh row — syncing the stale
// PrivateKey/ListenPort would silently change the server's identity and
// break every client. Deterministic interleaving: the test pre-holds
// wg9's lock; the apply goroutine completes its outer read (stale port),
// then parks on the lock. The test then mutates the row (as a completed
// stop->update->deploy would have) and releases. The in-lock re-read
// must pick up port 51999; without the fix the payload carries 51820.
func TestApplyClientChanges_ReReadsServerInsideLock(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDump(map[string][]string{}), nil)

	srv := testServer("wg9") // Port 51820
	srv.AutoRestart = true
	createServerRow(t, &srv)
	seedClient(t, srv.ID, "c", "pub", "10.240.0.5/32", nil)

	lock := serverLock("wg9")
	lock.Lock() // park the apply at the lock boundary

	done := make(chan error, 1)
	go func() {
		_, err := ApplyClientChanges(int(srv.ID))
		done <- err
	}()
	time.Sleep(50 * time.Millisecond) // outer read done; goroutine on Lock()

	if err := database.DB.Model(&domain.Server{}).Where("id = ?", srv.ID).Update("port", 51999).Error; err != nil {
		t.Fatalf("update port: %v", err)
	}
	lock.Unlock()

	if err := <-done; err != nil {
		t.Fatalf("apply: %v", err)
	}

	payload := f.lastSyncPayload("wg9")
	if !strings.Contains(payload, "ListenPort = 51999") {
		t.Fatalf("sync payload must carry the fresh port; got:\n%s", payload)
	}
	if strings.Contains(payload, "ListenPort = 51820") {
		t.Fatalf("stale ListenPort in payload:\n%s", payload)
	}
	// the on-disk conf must also be regenerated from the fresh row
	confPath := filepath.Join(os.Getenv("WG_SERVER_CONF_PATH"), "wg9.conf")
	onDisk, err := os.ReadFile(confPath)
	if err != nil {
		t.Fatalf("read conf: %v", err)
	}
	if !strings.Contains(string(onDisk), "ListenPort = 51999") {
		t.Fatalf("on-disk conf kept the stale port:\n%s", onDisk)
	}
}

// (f) Peer read failure: must fall back to the bounce, not sync on a
// half-known picture.
func TestApplyClientChanges_DumpFailureFallsBackToRestart(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, "", errors.New("dump exploded"))

	srv := testServer("wg9")
	srv.AutoRestart = true
	createServerRow(t, &srv)
	seedClient(t, srv.ID, "c", "pub", "10.240.0.5/32", nil)

	result, err := ApplyClientChanges(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplyRestarted {
		t.Fatalf("dump failure bounce: result=%v, want ApplyRestarted (not ApplySynced)", result)
	}
	if n := f.countOf("sync", "wg9"); n != 0 {
		t.Fatalf("syncconf on unreadable peer state, got %d (seq: %v)", n, f.sequence())
	}
	if n := f.countOf("down", "wg9"); n != 1 {
		t.Fatalf("expected restart fallback, got %d down calls (seq: %v)", n, f.sequence())
	}
}

// (g) syncconf failure (#27): fall back to the full restart so the change
// is still applied; the conf is regenerated either way.
func TestApplyClientChanges_SyncFailureFallsBackToRestart(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDump(map[string][]string{"pub": {"10.240.0.5/32"}}), nil)
	f.setSyncErr(errors.New("exit status 1"))

	srv := testServer("wg9")
	srv.AutoRestart = true
	createServerRow(t, &srv)
	seedClient(t, srv.ID, "c", "pub", "10.240.0.5/32", nil)

	result, err := ApplyClientChanges(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplyRestarted {
		t.Fatalf("result=%v, want ApplyRestarted (fallback applied the change)", result)
	}
	if n := f.countOf("sync", "wg9"); n != 1 {
		t.Fatalf("expected the one failed syncconf, got %d (seq: %v)", n, f.sequence())
	}
	if f.countOf("down", "wg9") != 1 || f.countOf("up", "wg9") != 1 {
		t.Fatalf("expected one down+up fallback restart (seq: %v)", f.sequence())
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("WG_SERVER_CONF_PATH"), "wg9.conf")); err != nil {
		t.Fatalf("conf should be regenerated: %v", err)
	}
}

// (g2) syncconf failure AND fallback restart failure: the error surfaces to
// the handler, naming the interface.
func TestApplyClientChanges_SyncAndRestartFailureSurfaces(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDump(map[string][]string{"pub": {"10.240.0.5/32"}}), nil)
	f.setSyncErr(errors.New("exit status 1"))

	// wg-quick down succeeds (via the fake), up fails
	fakeQuick := execWgQuick
	execWgQuick = func(args ...string) (string, error) {
		if len(args) > 0 && args[0] == "up" {
			return "fake: up failure", errors.New("exit status 1")
		}
		return fakeQuick(args...)
	}
	t.Cleanup(func() { execWgQuick = fakeQuick })

	srv := testServer("wg9")
	srv.AutoRestart = true
	createServerRow(t, &srv)
	seedClient(t, srv.ID, "c", "pub", "10.240.0.5/32", nil)

	result, err := ApplyClientChanges(int(srv.ID))
	if err == nil {
		t.Fatal("sync + restart failure must surface")
	}
	if result != ApplyNone {
		t.Fatalf("result=%v despite failure, want ApplyNone", result)
	}
	if !strings.Contains(err.Error(), "wg9") {
		t.Fatalf("error should name the interface: %v", err)
	}
}

// (h) Locking (successor to the #14 auto-restart serialization test):
// ApplyClientChanges must run entirely inside the per-interface critical
// section — a concurrent stop cannot land between the conf write and the
// syncconf, and ops never overlap.
func TestApplyClientChanges_SerializesWithLifecycleOps(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDump(map[string][]string{"c": {"10.240.0.5/32"}}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = true
	createServerRow(t, &srv)
	seedClient(t, srv.ID, "c", "pub", "10.240.0.5/32", nil)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				_, _ = ApplyClientChanges(int(srv.ID))
			} else {
				_ = StopServerLocked(srv)
			}
		}(i)
	}
	wg.Wait()

	// The overlap high-water mark is the real gate: syncconf counts as an
	// in-flight interface op (fakeExec tracks it alongside wg-quick), so a
	// stop landing between the conf write and the syncconf — or any other
	// interleaving — shows up as depth >= 2.
	if got := f.maxConcurrent("wg9"); got > 1 {
		t.Fatalf("syncconf and wg-quick overlapped %d-deep on wg9; lock failed (seq: %v)", got, f.sequence())
	}

	// No syncconf may follow a completed stop: the fake now removes wg9
	// from `wg show interfaces` on a successful down, so any apply that
	// acquires the lock after the stop must observe inactive and bail.
	// A sync after a down means the in-lock IsServerActive re-check was
	// skipped or the lock was bypassed — the exact #18-class bug.
	seq := f.sequence()
	sawDown := false
	for _, op := range seq {
		switch {
		case strings.HasPrefix(op, "down "):
			sawDown = true
		case strings.HasPrefix(op, "sync ") && sawDown:
			t.Fatalf("syncconf ran after a completed stop: %v", seq)
		}
	}
}

// Client fetch failure must abort before any exec: syncconf removes every
// live peer missing from the payload, so a partial or error-empty client
// list must never reach a running interface — not via syncconf, and not
// via the restart path either (the restart regenerates the same bad conf).
func TestApplyClientChanges_FetchErrorNeverSyncs(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDump(map[string][]string{"livePub": {"10.240.0.5/32"}}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = true
	createServerRow(t, &srv)
	seedClient(t, srv.ID, "c", "livePub", "10.240.0.5/32", nil)
	// force FetchServerClientsList to fail without touching the row we
	// just verified: drop the table out from under the query (simulates
	// DB failure mid-request)
	if err := database.DB.Migrator().DropTable("client"); err != nil {
		t.Fatalf("drop client table: %v", err)
	}

	result, err := ApplyClientChanges(int(srv.ID))
	if err == nil {
		t.Fatal("fetch failure must surface")
	}
	if result != ApplyNone {
		t.Fatalf("result=%v despite fetch failure, want ApplyNone", result)
	}
	if n := f.countOf("sync", "wg9"); n != 0 {
		t.Fatalf("syncconf ran on an unreadable client set (would drop live peers), got %d (seq: %v)", n, f.sequence())
	}
	if n := f.countOf("down", "wg9"); n != 0 {
		t.Fatalf("restart bounce on fetch failure must not run either, got %d (seq: %v)", n, f.sequence())
	}
}

// Legitimate delete-last-client: an empty payload IS correct then — the
// live peer was already deleted from the DB, and syncconf dropping it is
// exactly the intent. Pins that "zero clients" alone must not disable the
// sync (otherwise the last-client delete would strand a live peer).
func TestApplyClientChanges_LastClientDeleteSyncsEmptyPayload(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDump(map[string][]string{"gonePub": {"10.240.0.5/32"}}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = true
	createServerRow(t, &srv)
	seedClient(t, srv.ID, "gone", "gonePub", "10.240.0.5/32", nil)
	if err := database.DB.Where("public_key = ?", "gonePub").Delete(&domain.Client{}).Error; err != nil {
		t.Fatalf("delete: %v", err)
	}

	result, err := ApplyClientChanges(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplySynced {
		t.Fatalf("legitimate empty payload should sync (drops the deleted peer), got %v", result)
	}
	if n := f.countOf("sync", "wg9"); n != 1 {
		t.Fatalf("expected one syncconf, got %d (seq: %v)", n, f.sequence())
	}
	if payload := f.lastSyncPayload("wg9"); strings.Contains(payload, "gonePub") {
		t.Fatalf("deleted last peer still in payload:\n%s", payload)
	}
}
