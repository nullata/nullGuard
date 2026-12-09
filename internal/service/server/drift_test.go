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
	"testing"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/database"
)

// Tests for config drift detection (#5): CheckServerDrift must classify
// DB-vs-disk-vs-live correctly, fail closed (never "clean" on error),
// distinguish never-deployed from pending, and keep key material out of
// every user-facing string.

// driftEnv sets up DB + fake exec + conf dir + a claimed server row, and
// writes the expected conf to disk unless skipConfWrite.
func driftEnv(t *testing.T, clients []domain.Client) (*fakeExec, *domain.Server) {
	t.Helper()
	f := setupExecTest(t)
	srv := testServer("wg9")
	srv.HostedOn = owned("this-instance") // claimed: not never-deployed
	identity(t, "this-instance")
	createServerRow(t, &srv)
	for i := range clients {
		clients[i].ServerID = srv.ID
		if err := database.DB.Create(&clients[i]).Error; err != nil {
			t.Fatalf("seed client: %v", err)
		}
	}
	// make disk match the DB by default (simulates a healthy deploy)
	if err := GenerateServerConfig(srv); err != nil {
		t.Fatalf("seed conf: %v", err)
	}
	return f, &srv
}

// stubDump replaces the dump exec with fixed output for the drift path.
func stubDriftDump(t *testing.T, stdout string, err error) {
	t.Helper()
	orig := execWgShowDump
	execWgShowDump = func(string) (string, error) { return stdout, err }
	t.Cleanup(func() { execWgShowDump = orig })
}

// dumpRow renders an 8-field live peer row with explicit psk/keepalive.
func dumpRow(pub, ips, psk, keepalive string) string {
	return fmt.Sprintf("%s\t%s\t(none)\t%s\t0\t0\t0\t%s", pub, psk, ips, keepalive)
}

// liveDumpWithIface builds a full dump with an explicit interface row
// (privkey/port) so key/port drift cases can be expressed. Pass
// testServer's private key (dbPrivKey) for the matching cases.
const dbPrivKey = "aAAACAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" // == testServer("wg9").PrivateKey

func liveDumpWithIface(ifacePriv string, port int, peerRows ...string) string {
	lines := []string{fmt.Sprintf("%s\tpubkey\t%d\toff", ifacePriv, port)}
	lines = append(lines, peerRows...)
	return strings.Join(lines, "\n") + "\n"
}

func confFile(t *testing.T) string {
	t.Helper()
	return filepath.Join(os.Getenv("WG_SERVER_CONF_PATH"), "wg9.conf")
}

func TestCheckServerDrift_CleanRunning(t *testing.T) {
	f, srv := driftEnv(t, []domain.Client{
		{Name: "phone", PublicKey: "phonePub", PrivateKey: "cp", AddressCidr: "10.240.0.5/32", AllowedIps: "10.240.0.5/32", Keepalive: 25},
	})
	f.setActive("wg9")
	stubDriftDump(t, liveDumpWithIface(srv.PrivateKey, srv.Port,
		dumpRow("phonePub", "10.240.0.5/32", "(none)", "25")), nil)

	got := CheckServerDrift(*srv)
	if got.State != DriftOK {
		t.Fatalf("state=%s (%s), want ok", got.State, got.Detail)
	}
}

func TestCheckServerDrift_Classification(t *testing.T) {
	phone := func() domain.Client {
		// keepalive pinned to 25: GORM's default:30 tag applies to
		// zero-valued inserts, so a 0 here would silently store 30 and
		// every live-comparison fixture would disagree with the row.
		return domain.Client{Name: "phone", PublicKey: "phonePub", PrivateKey: "cp",
			AddressCidr: "10.240.0.5/32", AllowedIps: "10.240.0.5/32", Keepalive: 25}
	}

	cases := []struct {
		name     string
		active   string // fake active interface ("" = stopped)
		dump     string
		dumpErr  error
		tamper   func(t *testing.T, srv *domain.Server) // mutate disk/live side after seeding
		want     DriftState
		wantIn   string // substring of Detail ("" = any)
		notIn    string // substring that must NOT appear in Detail
		remote   bool
		noClient bool
	}{
		{
			name:   "stopped, conf in step -> ok",
			active: "",
			want:   DriftOK,
		},
		{
			name:   "running, live peer missing -> drifted",
			active: "wg9",
			dump:   liveDumpWithIface(dbPrivKey, 51820),
			want:   DriftDrifted,
			wantIn: "1 peer(s) missing",
		},
		{
			name:   "running, extra foreign peer -> drifted",
			active: "wg9",
			dump: liveDumpWithIface(dbPrivKey, 51820,
				dumpRow("phonePub", "10.240.0.5/32", "(none)", "25"),
				dumpRow("intruderPub", "10.240.0.9/32", "(none)", "off")),
			want:   DriftDrifted,
			wantIn: "1 peer(s) on the running server that nullGuard did not add",
		},
		{
			name:   "running, PSK injected on a peer -> drifted",
			active: "wg9",
			dump: liveDumpWithIface(dbPrivKey, 51820,
				dumpRow("phonePub", "10.240.0.5/32", "pAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "off")),
			want:   DriftDrifted,
			wantIn: "preshared key is set on phone",
			notIn:  "pAAAA", // the PSK value itself must never surface
		},
		{
			name:   "running, keepalive differs -> drifted",
			active: "wg9",
			dump: liveDumpWithIface(dbPrivKey, 51820,
				dumpRow("phonePub", "10.240.0.5/32", "(none)", "60")),
			want:   DriftDrifted,
			wantIn: "keepalive differs for phone",
		},
		{
			name:   "running, allowed-ips hand-moved (/32 .5 -> .3) -> drifted",
			active: "wg9",
			dump: liveDumpWithIface(dbPrivKey, 51820,
				dumpRow("phonePub", "10.240.0.3/32", "(none)", "25")),
			want:   DriftDrifted,
			wantIn: "routed addresses differ for phone",
			// regression guard for the uncoveredCidrs mistake: an in-subnet
			// /32 change is drift, union-of-uncovered would call it clean
		},
		{
			name:   "running, private key differs -> drifted",
			active: "wg9",
			dump: liveDumpWithIface("bAAACAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", 51820,
				dumpRow("phonePub", "10.240.0.5/32", "(none)", "25")),
			want:   DriftDrifted,
			wantIn: "different private key",
			notIn:  "bAAAC", // key material out of the summary
		},
		{
			name:   "running, listen port differs -> drifted",
			active: "wg9",
			dump: liveDumpWithIface(dbPrivKey, 51999,
				dumpRow("phonePub", "10.240.0.5/32", "(none)", "25")),
			want:   DriftDrifted,
			wantIn: "listen port differs",
		},
		{
			name:   "disk edited by hand (conf != DB) while live in sync -> pending, no restart prompt",
			active: "wg9",
			dump:   liveDumpWithIface(dbPrivKey, 51820, dumpRow("phonePub", "10.240.0.5/32", "(none)", "25")),
			tamper: func(t *testing.T, srv *domain.Server) {
				b, err := os.ReadFile(confFile(t))
				if err != nil {
					t.Fatal(err)
				}
				// plain os.WriteFile + explicit chmod: the point is to
				// mutate the file the way an editor would, WITHOUT the
				// mode-normalizing WriteToFile (0644 here would trip the
				// loose-permissions branch first and mask this case)
				b = append(b, []byte("\n# hand edit\n")...)
				if err := os.WriteFile(confFile(t), b, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(confFile(t), 0600); err != nil {
					t.Fatal(err)
				}
			},
			want:   DriftPending,
			wantIn: "running server already matches",
		},
		{
			name:   "disk out of step AND live differs -> pending, detail lists live findings",
			active: "wg9",
			dump:   liveDumpWithIface(dbPrivKey, 51820), // phone peer missing live
			tamper: func(t *testing.T, srv *domain.Server) {
				if err := os.WriteFile(confFile(t), []byte("stale\n"), 0600); err != nil {
					t.Fatal(err)
				}
			},
			want:   DriftPending,
			wantIn: "running server differs",
		},
		{
			name:   "conf missing on a claimed row -> pending",
			active: "",
			tamper: func(t *testing.T, srv *domain.Server) {
				if err := os.Remove(confFile(t)); err != nil {
					t.Fatal(err)
				}
			},
			want:   DriftPending,
			wantIn: "no config file on disk",
		},
		{
			name:   "conf mode looser than 0600 -> pending",
			active: "",
			tamper: func(t *testing.T, srv *domain.Server) {
				if err := os.Chmod(confFile(t), 0644); err != nil {
					t.Fatal(err)
				}
			},
			want:   DriftPending,
			wantIn: "permissions",
		},
		{
			name:    "dump exec fails while running, disk clean -> unknown (fail closed)",
			active:  "wg9",
			dumpErr: errors.New("wg: No such device"),
			want:    DriftUnknown,
		},
		{
			name:   "dump parse fails while running, disk out of step -> pending wins over unknown",
			active: "wg9",
			dump:   "garbage without enough fields\n",
			tamper: func(t *testing.T, srv *domain.Server) { _ = os.WriteFile(confFile(t), []byte("stale\n"), 0600) },
			want:   DriftPending,
		},
		{
			name:   "remote-owned -> remote, no execs",
			active: "wg9",
			remote: true,
			want:   DriftRemote,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clients := []domain.Client{phone()}
			if tc.noClient {
				clients = nil
			}
			f, srv := driftEnv(t, clients)
			if tc.remote {
				other := "other-instance"
				srv.HostedOn = &other
				if err := database.DB.Model(srv).Update("hosted_on", other).Error; err != nil {
					t.Fatal(err)
				}
			}
			if tc.tamper != nil {
				tc.tamper(t, srv)
			}
			if tc.active != "" {
				f.setActive(tc.active)
			}
			if tc.dump != "" {
				stubDriftDump(t, tc.dump, nil)
			} else if tc.dumpErr != nil {
				stubDriftDump(t, "", tc.dumpErr)
			} else if tc.active != "" {
				// active but no dump specified: healthy live state
				stubDriftDump(t, liveDumpWithIface(srv.PrivateKey, srv.Port,
					dumpRow("phonePub", "10.240.0.5/32", "(none)", "25")), nil)
			}

			got := CheckServerDrift(*srv)
			if got.State != tc.want {
				t.Fatalf("state=%s detail=%q, want %s", got.State, got.Detail, tc.want)
			}
			if tc.wantIn != "" && !strings.Contains(got.Detail, tc.wantIn) {
				t.Fatalf("detail %q missing %q", got.Detail, tc.wantIn)
			}
			if tc.notIn != "" && strings.Contains(got.Detail, tc.notIn) {
				t.Fatalf("detail %q leaks %q", got.Detail, tc.notIn)
			}
		})
	}
}

func TestCheckServerDrift_NeverDeployed(t *testing.T) {
	f := setupExecTest(t)
	_ = f
	srv := testServer("wg9") // HostedOn nil: never claimed
	createServerRow(t, &srv)

	got := CheckServerDrift(srv)
	if got.State != DriftNeverDeployed {
		t.Fatalf("state=%s (%s), want never-deployed", got.State, got.Detail)
	}
}

func TestCheckServerDrift_NoClientsStopped(t *testing.T) {
	// empty client list with a correctly-rendered (empty-peer) conf and a
	// stopped interface is genuinely clean — distinguishable from the
	// error path, which fetch failures route to unknown
	_, srv := driftEnv(t, nil)
	got := CheckServerDrift(*srv)
	if got.State != DriftOK {
		t.Fatalf("state=%s (%s), want ok", got.State, got.Detail)
	}
}

func TestCanonicalAllowedIPs_HostBitsMasked(t *testing.T) {
	// DB side and dump side may spell the same network differently
	// (10.240.0.0/24 vs 10.240.0.77/24); canonical masks make them equal.
	a := canonicalSet(canonicalAllowedIPs([]string{"10.240.0.0/24", "192.168.5.0/24"}))
	b := canonicalSet(canonicalAllowedIPs([]string{"10.240.0.77/24", "192.168.5.0/24"}))
	if !sameCidrSet(a, b) {
		t.Fatalf("canonical sets differ: %v vs %v", a, b)
	}
	// unparseable entries pass through and differ from anything else
	c := canonicalAllowedIPs([]string{"garbage"})
	if c[0] != "garbage" {
		t.Fatalf("unparseable entry changed: %q", c[0])
	}
}

func TestLiveInterfaceFromDump_Parsing(t *testing.T) {
	// a real 44-char base64 PSK (32 decoded bytes) — "pskVALUE" is not
	// one and would parse as pskUnknown under the three-state parser
	const validPsk = "87Gb2pwg8a0q2eLc2XVd0mBQjL7z8s9bR6r7Yq1Z4Xg="
	out := liveDumpWithIface("aAAACAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", 51820,
		dumpRow("pub1", "10.240.0.2/32,10.10.0.0/16", "(none)", "25"),
		dumpRow("pub2", "(none)", "(none)", "off"),
		dumpRow("pub3", "10.240.0.3/32", validPsk, "off"))
	orig := execWgShowDump
	execWgShowDump = func(string) (string, error) { return out, nil }
	t.Cleanup(func() { execWgShowDump = orig })
	live, err := liveInterfaceFromDump("wg9")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if live.privateKey != "aAAACAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" {
		t.Fatalf("privkey wrong: %q", live.privateKey)
	}
	if live.listenPort != "51820" {
		t.Fatalf("port wrong: %q", live.listenPort)
	}
	if len(live.peers) != 3 {
		t.Fatalf("peers=%d, want 3", len(live.peers))
	}
	if got := live.peers["pub1"].allowedIPs; len(got) != 2 {
		t.Fatalf("pub1 allowedIPs=%v", got)
	}
	if len(live.peers["pub2"].allowedIPs) != 0 {
		t.Fatalf("pub2 (none) must be empty, got %v", live.peers["pub2"].allowedIPs)
	}
	if live.peers["pub3"].pskState != pskKnown || live.peers["pub1"].pskState != pskUnset {
		t.Fatal("psk states wrong")
	}
	if live.peers["pub1"].keepalive != "25" || live.peers["pub2"].keepalive != "off" {
		t.Fatal("keepalive fields wrong")
	}
	_ = out
}

func TestLiveInterfaceFromDump_FailClosed(t *testing.T) {
	orig := execWgShowDump
	t.Cleanup(func() { execWgShowDump = orig })

	// malformed peer line: error, and the message must NOT quote the
	// line (it could be the interface row holding the private key)
	execWgShowDump = func(string) (string, error) {
		return "aAAACAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\tpubkey\t51820\toff\nbroken-line\n", nil
	}
	_, err := liveInterfaceFromDump("wg9")
	if err == nil {
		t.Fatal("expected error for malformed line")
	}
	if strings.Contains(err.Error(), "aAAAC") {
		t.Fatalf("error leaks private key: %v", err)
	}

	// exec failure propagates
	execWgShowDump = func(string) (string, error) { return "", errors.New("boom") }
	if _, err := liveInterfaceFromDump("wg9"); err == nil {
		t.Fatal("expected exec error")
	}
}

// wireguard-tools prints no header row, but a defensive one must be
// skipped, never parsed as a peer named "public key".
func TestLiveInterfaceFromDump_HeaderRowSkipped(t *testing.T) {
	header := "public key\tpreshared key\tendpoint\tallowed ips\tlatest handshake\ttransfer-rx\ttransfer-tx\tpersistent keepalive"
	dump := liveDumpWithIface("aAAACAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", 51820,
		header, dumpRow("pub1", "10.240.0.5/32", "(none)", "off"))
	live, err := liveInterfaceFromDumpStub(t, dump)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, bad := live.peers["public key"]; bad || len(live.peers) != 1 {
		t.Fatalf("header parsed as a peer: %v", live.peers)
	}
}

func TestDiffLive_DetailHasNoKeyMaterial(t *testing.T) {
	srv := testServer("wg9")
	clients := []domain.Client{{Name: "phone", PublicKey: "phonePub", AddressCidr: "10.240.0.5/32", AllowedIps: "10.240.0.5/32"}}
	live, err := liveInterfaceFromDumpStub(t, liveDumpWithIface("SECRETPRIV", 51820,
		dumpRow("phonePub", "10.240.0.5/32", "SECRETPSK", "off")))
	if err != nil {
		t.Fatal(err)
	}
	findings := diffLive(srv, live, clients)
	joined := strings.Join(findings, "; ")
	if !strings.Contains(joined, "different private key") || !strings.Contains(joined, "preshared key") {
		t.Fatalf("expected key/psk findings, got: %s", joined)
	}
	if strings.Contains(joined, "SECRETPRIV") || strings.Contains(joined, "SECRETPSK") {
		t.Fatalf("findings leak secret values: %s", joined)
	}
}

func liveInterfaceFromDumpStub(t *testing.T, dump string) (*liveInterface, error) {
	t.Helper()
	orig := execWgShowDump
	execWgShowDump = func(string) (string, error) { return dump, nil }
	t.Cleanup(func() { execWgShowDump = orig })
	return liveInterfaceFromDump("wg9")
}

// ---- PSK drift (#44) ----

// The PSK comparisons the classification table cannot express: a case
// needs a client ROW carrying a PSK (the table's phone() has none), so
// these get their own test. Both directions matter — a matching PSK must
// read clean (a false drift alarm would erode trust in the whole panel),
// and a stale/unexpected PSK must read drifted with no key material.
func TestCheckServerDrift_PresharedKey(t *testing.T) {
	const dbPsk = "QaJdMO9zGA+mS+sKABCwrJXM+IJC+NariMtpmuXQ3pY="
	const otherPsk = "9kw2J1GeP6Tf9GVh7WPE+FOt7pgIBMzrmh0V2LMfZxY="

	phoneWithPsk := func(psk *string) domain.Client {
		return domain.Client{Name: "phone", PublicKey: "phonePub", PrivateKey: "cp",
			AddressCidr: "10.240.0.5/32", AllowedIps: "10.240.0.5/32",
			Keepalive: 25, PresharedKey: psk}
	}

	tests := []struct {
		name     string
		clientPS *string // the DB row's PSK (nil = no PSK stored)
		livePsk  string  // the dump's PSK field for phonePub
		want     DriftState
		wantIn   string
		notIn    string
	}{
		{
			name:     "DB PSK matches the live one -> ok",
			clientPS: owned(dbPsk),
			livePsk:  dbPsk,
			want:     DriftOK,
		},
		{
			name:     "DB has no PSK, live has one -> drifted (unexpected key)",
			clientPS: nil,
			livePsk:  dbPsk,
			want:     DriftDrifted,
			wantIn:   "preshared key is set on phone",
			notIn:    "QaJd",
		},
		{
			name:     "DB PSK differs from the live one -> drifted (regenerated, not applied)",
			clientPS: owned(otherPsk),
			livePsk:  dbPsk,
			want:     DriftDrifted,
			wantIn:   "phone",
			notIn:    "QaJd",
		},
		{
			name:     "DB has a PSK, live has none -> drifted (stale key removed by hand)",
			clientPS: owned(dbPsk),
			livePsk:  "(none)",
			want:     DriftDrifted,
			wantIn:   "phone",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := driftEnv(t, []domain.Client{phoneWithPsk(tc.clientPS)})
			f.setActive("wg9")
			stubDriftDump(t, liveDumpWithIface(dbPrivKey, 51820,
				dumpRow("phonePub", "10.240.0.5/32", tc.livePsk, "25")), nil)

			got := CheckServerDrift(*srv)
			if got.State != tc.want {
				t.Fatalf("state=%s detail=%q, want %s", got.State, got.Detail, tc.want)
			}
			if tc.wantIn != "" && !strings.Contains(got.Detail, tc.wantIn) {
				t.Fatalf("detail %q missing %q", got.Detail, tc.wantIn)
			}
			if tc.notIn != "" && strings.Contains(got.Detail, tc.notIn) {
				t.Fatalf("detail %q leaks %q", got.Detail, tc.notIn)
			}
		})
	}
}

// An UNREADABLE live PSK field (not 32 bytes when base64-decoded —
// should never happen with upstream wg, but a hand-built or patched tool
// could produce it) must be reported as unknown-state, never silently
// treated as "no key" or "wrong key". The value is never logged.
func TestCheckServerDrift_UnreadablePskIsUnknownState(t *testing.T) {
	got, state := parsePskField("not-a-valid-psk")
	if state != pskUnknown {
		t.Fatalf("state=%d, want pskUnknown", state)
	}
	if got != "" {
		t.Fatalf("unknown PSK must not be retained: %q", got)
	}

	// and the drift path stays clean on an unreadable field rather than
	// raising a bogus finding (fail-closed happens at the interface level,
	// not by inventing PSK drift)
	f, srv := driftEnv(t, []domain.Client{{
		Name: "phone", PublicKey: "phonePub", PrivateKey: "cp",
		AddressCidr: "10.240.0.5/32", AllowedIps: "10.240.0.5/32", Keepalive: 25,
	}})
	f.setActive("wg9")
	stubDriftDump(t, liveDumpWithIface(dbPrivKey, 51820,
		dumpRow("phonePub", "10.240.0.5/32", "Z2FyYmFnZQ==", "25")), nil)

	out := CheckServerDrift(*srv)
	if strings.Contains(out.Detail, "Z2Fy") {
		t.Fatalf("detail leaks the unreadable PSK field: %q", out.Detail)
	}
}
