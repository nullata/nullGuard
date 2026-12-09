// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package server

import (
	"bytes"
	"errors"
	"fmt"
	"log"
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

// ---- Per-client preshared key (#44): the apply side ----

// dumpPeerRowWithPsk renders an 8-field live peer row with an explicit
// preshared-key field (dumpPeerRow always prints "(none)" there).
func dumpPeerRowWithPsk(pub, ips, psk string) string {
	if ips == "" {
		ips = "(none)"
	}
	return fmt.Sprintf("%s\t%s\t(none)\t%s\t0\t0\toff\toff", pub, psk, ips)
}

// liveDumpWithPsk builds a dump with per-peer PSK fields. allowed maps
// pubkey -> the peer's allowed-ips field as wg would print it.
func liveDumpWithPsk(ifaceRow string, allowed map[string]string, psk map[string]string) string {
	lines := []string{ifaceRow}
	for pub, p := range psk {
		lines = append(lines, dumpPeerRowWithPsk(pub, allowed[pub], p))
	}
	return strings.Join(lines, "\n") + "\n"
}

const testPsk = "QaJdMO9zGA+mS+sKABCwrJXM+IJC+NariMtpmuXQ3pY="
const testPsk2 = "9kw2J1GeP6Tf9GVh7WPE+FOt7pgIBMzrmh0V2LMfZxY="

// seedClientWithPsk inserts a client row carrying a PSK.
func seedClientWithPsk(t *testing.T, srvID uint, name, pubkey, addr, psk string) {
	t.Helper()
	c := domain.Client{
		ServerID: srvID, Name: name, PublicKey: pubkey, PrivateKey: "cpriv" + pubkey,
		AddressCidr: addr, AllowedIps: addr, PresharedKey: &psk,
	}
	if err := database.DB.Create(&c).Error; err != nil {
		t.Fatalf("seed client %s: %v", name, err)
	}
}

// A client whose PSK was DISABLED in the DB (now NULL) while the interface
// still holds the old key: syncconf cannot clear it (omitting the line
// means "keep"), so the apply must follow up with an explicit
// `wg set ... preshared-key /dev/null`. This is the clear-to-NULL pass.
// Mutation check: removing the clear pass leaves the stale PSK live — the
// client's new no-PSK config would never connect.
func TestApplyClientChangesForced_DisabledPskIsClearedLive(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	// live interface still has the old PSK on this peer
	stubLiveDump(t, liveDumpWithPsk(dumpIfaceRow,
		map[string]string{"phonePub": "10.240.0.5/32"},
		map[string]string{"phonePub": testPsk}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = false
	createServerRow(t, &srv)
	// DB says: no PSK (the disable just happened — column is NULL)
	seedClient(t, srv.ID, "phone", "phonePub", "10.240.0.5/32", nil)

	result, err := ApplyClientChangesForced(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplySynced {
		t.Fatalf("result=%v, want ApplySynced", result)
	}

	// the stale PSK must have been cleared explicitly
	setCalls := f.setCallsOf()
	if len(setCalls) != 1 {
		t.Fatalf("want exactly one `wg set` clear call, got %d: %v", len(setCalls), setCalls)
	}
	call := setCalls[0]
	if !strings.Contains(call, "wg9") || !strings.Contains(call, "phonePub") {
		t.Fatalf("clear call does not target the right peer: %q", call)
	}
	if !strings.Contains(call, "preshared-key") || !strings.Contains(call, "/dev/null") {
		t.Fatalf("clear call is not a preshared-key /dev/null removal: %q", call)
	}
	// the PSK VALUE must never be on argv (it would show in ps)
	if strings.Contains(call, testPsk) {
		t.Fatalf("PSK value leaked into argv: %q", call)
	}

	// and the synced payload + on-disk conf carry no PSK line for this peer
	payload := f.lastSyncPayload("wg9")
	if strings.Contains(payload, "PresharedKey") {
		t.Fatalf("syncconf payload still carries a PresharedKey line:\n%s", payload)
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv("WG_SERVER_CONF_PATH"), "wg9.conf"))
	if err != nil {
		t.Fatalf("conf not regenerated: %v", err)
	}
	if strings.Contains(string(data), "PresharedKey") {
		t.Fatalf("on-disk conf still carries a PresharedKey line:\n%s", data)
	}
}

// The inverse: a client whose PSK was ENABLED/REGENERATED in the DB while
// the interface holds the OLD (or no) PSK. syncconf carries the new value
// (the payload includes the PresharedKey line), so NO clear pass runs —
// clearing here would delete the key we just set.
func TestApplyClientChangesForced_NewPskIsSyncedNotCleared(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	// live interface has the OLD psk for this peer
	stubLiveDump(t, liveDumpWithPsk(dumpIfaceRow,
		map[string]string{"phonePub": "10.240.0.5/32"},
		map[string]string{"phonePub": testPsk}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = false
	createServerRow(t, &srv)
	// DB says: a NEW psk (regenerate just happened)
	seedClientWithPsk(t, srv.ID, "phone", "phonePub", "10.240.0.5/32", testPsk2)

	result, err := ApplyClientChangesForced(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplySynced {
		t.Fatalf("result=%v, want ApplySynced", result)
	}

	// no clear pass: the new PSK rides the syncconf payload
	if calls := f.setCallsOf(); len(calls) != 0 {
		t.Fatalf("enabling/regenerating a PSK must not run a clear pass, got %v", calls)
	}
	payload := f.lastSyncPayload("wg9")
	if !strings.Contains(payload, "PresharedKey = "+testPsk2) {
		t.Fatalf("syncconf payload missing the new PSK:\n%s", payload)
	}
	if strings.Contains(payload, testPsk) {
		t.Fatalf("syncconf payload still carries the OLD PSK:\n%s", payload)
	}
}

// A peer already in the desired state (DB and interface agree on the PSK)
// must not trigger any clear or sync churn beyond the normal apply.
func TestApplyClientChangesForced_MatchingPskNoClear(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDumpWithPsk(dumpIfaceRow,
		map[string]string{"phonePub": "10.240.0.5/32"},
		map[string]string{"phonePub": testPsk}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = false
	createServerRow(t, &srv)
	seedClientWithPsk(t, srv.ID, "phone", "phonePub", "10.240.0.5/32", testPsk)

	result, err := ApplyClientChangesForced(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplySynced {
		t.Fatalf("result=%v, want ApplySynced", result)
	}
	if calls := f.setCallsOf(); len(calls) != 0 {
		t.Fatalf("matching PSK must not run a clear pass, got %v", calls)
	}
}

// If the `wg set` clear fails, the apply must fall back to a full restart
// (wg-quick down/up rebuilds the peer set clean) rather than leave the
// stale PSK live with a success result.
func TestApplyClientChangesForced_PskClearFailureFallsBackToRestart(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDumpWithPsk(dumpIfaceRow,
		map[string]string{"phonePub": "10.240.0.5/32"},
		map[string]string{"phonePub": testPsk}), nil)
	f.setErr = errors.New("wg set exploded")

	srv := testServer("wg9")
	srv.AutoRestart = false
	createServerRow(t, &srv)
	seedClient(t, srv.ID, "phone", "phonePub", "10.240.0.5/32", nil)

	result, err := ApplyClientChangesForced(int(srv.ID))
	if err != nil {
		t.Fatalf("apply should recover via restart, not error: %v", err)
	}
	if result != ApplyRestarted {
		t.Fatalf("result=%v, want ApplyRestarted after a failed clear", result)
	}
	// the bounce actually ran
	if n := f.countOf("down", "wg9") + f.countOf("up", "wg9"); n == 0 {
		t.Fatalf("expected a wg-quick bounce after the failed clear (seq: %v)", f.sequence())
	}
}

// A client DELETED while its peer still holds a PSK live: syncconf
// removes the peer from the payload, which deletes it from the
// interface, so there is nothing left to clear — issuing `wg set` for
// it would target a peer that no longer exists (wg(8) errors on an
// unknown public key). The pre-fix rule "live PSK != desired PSK"
// matched here and fired a bogus clear; this pins the corrected rule.
// Mutation check: comparing against the pre-syncconf dump instead of
// the surviving-peer set fails this test.
func TestApplyClientChangesForced_DeletedClientWithPskNoClear(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	// interface still has the deleted client's peer, with its PSK
	stubLiveDump(t, liveDumpWithPsk(dumpIfaceRow,
		map[string]string{"gonePub": "10.240.0.9/32"},
		map[string]string{"gonePub": testPsk}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = false
	createServerRow(t, &srv)
	// DB has no client rows at all: the deletion is the change

	result, err := ApplyClientChangesForced(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplySynced {
		t.Fatalf("result=%v, want ApplySynced", result)
	}
	if calls := f.setCallsOf(); len(calls) != 0 {
		t.Fatalf("a deleted peer is gone after syncconf; no clear expected, got %v", calls)
	}
	// the deleted peer must be absent from the synced payload
	if payload := f.lastSyncPayload("wg9"); strings.Contains(payload, "gonePub") {
		t.Fatalf("deleted peer still in syncconf payload:\n%s", payload)
	}
}

// wg's config parser echoes the token it choked on ("Key is not the
// correct length or format: <value>", "Line unrecognized: <key> =
// <value>"). A malformed PresharedKey/PrivateKey line in a tampered DB
// row would therefore put key material in the log AND in the error the
// API returns to the client. Everything wg/wg-quick prints must be
// scrubbed first.
// Mutation check: swapping scrubToolStderr back for strings.TrimSpace
// fails this test.
func TestScrubToolStderr_RemovesKeyMaterial(t *testing.T) {
	const secret = "QaJdMO9zGA+mS+sKABCwrJXM+IJC+NariMtpmuXQ3pY="

	cases := []struct {
		name  string
		in    string
		want  string // must be present
		notIn string // must be absent
	}{
		{
			name:  "parser echoes a bad key value",
			in:    "Key is not the correct length or format: " + secret + "\n",
			want:  "Key is not the correct length or format",
			notIn: secret,
		},
		{
			name:  "unrecognized line echoes the whole assignment",
			in:    "Line unrecognized: PresharedKey = " + secret,
			want:  "Line unrecognized",
			notIn: secret,
		},
		{
			name:  "private key echoed",
			in:    "Mismatched private and public keys: bAAACAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
			want:  "Mismatched",
			notIn: "bAAAC",
		},
		{
			name:  "backtick-wrapped token",
			in:    "conf: `" + secret + "` is invalid",
			want:  "[redacted]",
			notIn: secret,
		},
		{
			name:  "quoted token",
			in:    `bad key "` + secret + `"`,
			want:  "[redacted]",
			notIn: secret,
		},
		{
			name:  "an ordinary failure keeps its message",
			in:    "RTNETLINK answers: Operation not permitted",
			want:  "RTNETLINK answers: Operation not permitted",
			notIn: "[redacted]", // no over-scrubbing of benign output
		},
		{
			name: "short identifiers are not redacted",
			in:   "wg0: Unknown interface",
			want: "wg0",
		},
		{"empty stays empty", "", "", ""},

		// The four cases below are the EXACT bytes wg v1.0.20250521
		// prints, captured by running it against a bad conf:
		//   $ wg setconf wg0 bad.conf
		//   Line unrecognized: `PresharedKey=bad-value_x'
		// config.c opens with a backtick and CLOSES WITH AN
		// APOSTROPHE, so a paired-backtick pattern never matches. The
		// values here are deliberately NOT 32+ base64-alphabet chars —
		// that is precisely what slipped through before.
		{
			name:  "real wg: backtick-open apostrophe-close, hyphenated value",
			in:    "Line unrecognized: `PresharedKey=bad-value_x'\nConfiguration parsing error",
			want:  "Line unrecognized",
			notIn: "bad-value_x",
		},
		{
			name:  "real wg: short value",
			in:    "Line unrecognized: `PresharedKey=short'\nConfiguration parsing error",
			want:  "Line unrecognized",
			notIn: "short",
		},
		{
			name:  "real wg: underscore and hyphen in a long value",
			in:    "Line unrecognized: `PresharedKey=abc-DEF_ghi-jkl-mno-pqr-stu-vwx'\n",
			want:  "Line unrecognized",
			notIn: "abc-DEF",
		},
		{
			name:  "real wg: bad private key",
			in:    "Line unrecognized: `PrivateKey=not-a-key'",
			want:  "Line unrecognized",
			notIn: "not-a-key",
		},
		{
			name:  "multi-line output is not over-scrubbed",
			in:    "# [Interface]\nLine unrecognized: `PrivateKey=abc'\nRTNETLINK answers: Operation not permitted",
			want:  "RTNETLINK answers: Operation not permitted",
			notIn: "abc",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := scrubToolStderr(tc.in)
			if tc.want != "" && !strings.Contains(got, tc.want) {
				t.Fatalf("scrubbed %q missing %q (got %q)", tc.in, tc.want, got)
			}
			if tc.notIn != "" && strings.Contains(got, tc.notIn) {
				t.Fatalf("scrubbed %q still contains %q (got %q)", tc.in, tc.notIn, got)
			}
		})
	}
}

// End to end on the leaking path: a syncconf failure whose stderr carries
// a key must surface it scrubbed in the log. This is the path that puts
// wg's stderr into log.Printf, so the assertion captures log output.
// Mutation check: reverting to strings.TrimSpace leaks the secret into
// the captured log and fails this test.
func TestApplyClientChangesForced_SyncconfFailureScrubbed(t *testing.T) {
	f := setupExecTest(t)
	_ = f
	f.setActive("wg9")
	stubLiveDump(t, liveDump(map[string][]string{"phonePub": {"10.240.0.5/32"}}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = false
	createServerRow(t, &srv)
	seedClient(t, srv.ID, "phone", "phonePub", "10.240.0.5/32", nil)

	const secret = "ZmFrZUtleU1hdGVyaWFsVGhhdFdnd291bGRFY2hvTwAAAAAAAA=="

	// capture the log while the apply runs
	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	// a syncconf that fails while echoing key material in its stderr
	origSync := execWgSyncConf
	execWgSyncConf = func(string, string) (string, error) {
		return "Line unrecognized: PresharedKey = " + secret, errors.New("syncconf failed")
	}
	t.Cleanup(func() { execWgSyncConf = origSync })

	result, err := ApplyClientChangesForced(int(srv.ID))
	if err != nil {
		t.Fatalf("apply should recover via the fallback restart: %v", err)
	}
	if result != ApplyRestarted {
		t.Fatalf("result=%v, want ApplyRestarted after a syncconf failure", result)
	}

	logged := logBuf.String()
	if strings.Contains(logged, "ZmFrZUtl") {
		t.Fatalf("key material reached the log:\n%s", logged)
	}
	// the failure is still reported usefully (not over-scrubbed away)
	if !strings.Contains(logged, "syncconf failed") {
		t.Fatalf("log lost the syncconf failure reason:\n%s", logged)
	}
}

// A peer whose dump PSK field we cannot parse (a patched or vendored wg
// that prints something other than a key or "(none)"): the DB says this
// client wants NO PSK, so clearing is the safe direction — idempotent if
// there is no key, and it removes one if a peer holds a key we cannot
// read. Skipping it (the pre-fix behaviour) left a possible live key the
// database says should be gone while reporting a clean sync.
//
// "(hidden)" is used as the unknown token because that is what a
// key-hiding wg build plausibly prints.
func TestApplyClientChangesForced_UnknownPskStateIsCleared(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDumpWithPsk(dumpIfaceRow,
		map[string]string{"phonePub": "10.240.0.5/32"},
		map[string]string{"phonePub": "(hidden)"}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = false
	createServerRow(t, &srv)
	// no PSK in the DB for this client
	seedClient(t, srv.ID, "phone", "phonePub", "10.240.0.5/32", nil)

	result, err := ApplyClientChangesForced(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplySynced {
		t.Fatalf("result=%v, want ApplySynced", result)
	}

	// the clear ran for the unreadable peer
	sets := f.setCallsOf()
	if len(sets) != 1 {
		t.Fatalf("expected exactly 1 wg set call (the clear) for the unknown-state peer, got %d: %v",
			len(sets), sets)
	}
	if !strings.Contains(sets[0], "preshared-key") || !strings.Contains(sets[0], "phonePub") {
		t.Fatalf("the single wg set call is not the expected clear: %q", sets[0])
	}
}

// The inverse: an unreadable PSK field on a client that DOES want a PSK
// must NOT be cleared. The payload sets the desired key and we cannot
// judge the live one, so touching it risks deleting the key we just
// applied. This is the other half of the rule — the clear only ever
// fires when the DB wants no key.
func TestApplyClientChangesForced_UnknownPskStateKeptWhenWanted(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg9")
	stubLiveDump(t, liveDumpWithPsk(dumpIfaceRow,
		map[string]string{"phonePub": "10.240.0.5/32"},
		map[string]string{"phonePub": "(hidden)"}), nil)

	srv := testServer("wg9")
	srv.AutoRestart = false
	createServerRow(t, &srv)
	seedClientWithPsk(t, srv.ID, "phone", "phonePub", "10.240.0.5/32", testPsk)

	result, err := ApplyClientChangesForced(int(srv.ID))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result != ApplySynced {
		t.Fatalf("result=%v, want ApplySynced", result)
	}
	if sets := f.setCallsOf(); len(sets) != 0 {
		t.Fatalf("cleared a PSK the DB wants: %v", sets)
	}
}
