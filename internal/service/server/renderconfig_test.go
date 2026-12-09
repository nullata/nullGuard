// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package server

import (
	"strings"
	"testing"

	"nullguard/internal/domain"
	"nullguard/internal/testutil"
)

// renderServerConfig must keep the wg-quick payload byte-identical to the
// file GenerateServerConfig writes, and produce a wg-only payload that
// `wg syncconf` accepts: no wg-quick-only keys (Address, PostUp, PostDown),
// native keys only, and the identical peer blocks.
func TestRenderServerConfig_WgOnlyVariant(t *testing.T) {
	testutil.NewTestDB(t)
	dir := t.TempDir()
	t.Setenv("WG_SERVER_CONF_PATH", dir)

	srv := testServer("wg9")
	srv.Comment = "edge"
	postUp := "iptables -A FORWARD -i wg9 -j ACCEPT"
	postDown := "iptables -D FORWARD -i wg9 -j ACCEPT"
	srv.PostUp = &postUp
	srv.PostDown = &postDown

	exposed := "192.168.5.0/24,10.10.0.0/16"
	clients := []domain.Client{
		{
			Name: "laptop", PublicKey: "laptopPub", AddressCidr: "10.240.0.5/32",
			AllowedIps: "10.240.0.5/32", ExposedLans: &exposed, Keepalive: 25,
		},
		{
			Name: "phone", PublicKey: "phonePub", AddressCidr: "10.240.0.6/32",
			AllowedIps: "10.240.0.6/32", Keepalive: 0,
		},
	}

	full, wgOnly := renderServerConfig(srv, clients)

	// full must carry everything wg-quick needs, incl. hooks and comment
	for _, want := range []string{"# edge", "Address = 10.240.0.1/24", postUp, postDown, "ListenPort = 51820", "PrivateKey = "} {
		if !strings.Contains(full, want) {
			t.Fatalf("full payload missing %q:\n%s", want, full)
		}
	}

	// wg-only must not contain any wg-quick-only key: wg syncconf rejects
	// the whole file on the first unrecognized line ("Line unrecognized:
	// Address=..."), applying nothing.
	for _, forbidden := range []string{"Address =", "PostUp", "PostDown", "SaveConfig", "DNS", "Table", "MTU"} {
		if strings.Contains(wgOnly, forbidden) {
			t.Fatalf("wg-only payload contains wg-quick-only key %q:\n%s", forbidden, wgOnly)
		}
	}
	for _, want := range []string{"[Interface]", "PrivateKey = aAAACAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "ListenPort = 51820"} {
		if !strings.Contains(wgOnly, want) {
			t.Fatalf("wg-only payload missing %q:\n%s", want, wgOnly)
		}
	}

	// peer blocks must be identical in both payloads: every peer, exposed
	// LAN expansion, keepalive — syncconf removes any peer missing from
	// the payload, so a rendering bug drops live tunnels.
	for _, want := range []string{
		"# laptop", "PublicKey = laptopPub", "AllowedIPs = 10.240.0.5/32, 192.168.5.0/24, 10.10.0.0/16", "PersistentKeepalive = 25",
		"# phone", "PublicKey = phonePub", "AllowedIPs = 10.240.0.6/32",
	} {
		if !strings.Contains(full, want) {
			t.Fatalf("full payload missing %q:\n%s", want, full)
		}
		if !strings.Contains(wgOnly, want) {
			t.Fatalf("wg-only payload missing %q:\n%s", want, wgOnly)
		}
	}
	if n := strings.Count(full, "[Peer]"); n != 2 {
		t.Fatalf("full payload has %d peers, want 2:\n%s", n, full)
	}
	if n := strings.Count(wgOnly, "[Peer]"); n != 2 {
		t.Fatalf("wg-only payload has %d peers, want 2 (syncconf would drop the rest):\n%s", n, wgOnly)
	}

	// the peer sections themselves must be byte-identical between variants
	if !strings.HasSuffix(full, strings.TrimPrefix(wgOnly, wgOnly[:strings.Index(wgOnly, "\n[Peer]")])) &&
		!strings.Contains(full, wgOnly[strings.Index(wgOnly, "\n[Peer]"):]) {
		t.Fatalf("peer sections differ between full and wg-only payloads")
	}
}

// Structural guarantee the syncconf path leans on: the [Interface] section
// of the wg-only payload is rendered from server fields ONLY — anything
// client-supplied (name, keys, CIDRs) can appear strictly after the first
// [Peer] header. That bounds what a validated-escape (DB drift) payload can
// reach: interface-scoped keys (PrivateKey, ListenPort) can never be
// injected by client data, and unknown keys inside a [Peer] section make
// `wg syncconf` abort the whole file (fail closed — no partial apply, no
// dropped peers). The active gate remains validation (#19: client Name is
// regex-restricted, keys are single-line) — pinned here as KNOWN behavior,
// mirroring TestGenerateServerConfig_CommentStaysSingleLineWhenValid.
func TestRenderServerConfig_WgOnlyInterfaceSectionIsServerOnly(t *testing.T) {
	testutil.NewTestDB(t)

	srv := testServer("wg9")
	clients := []domain.Client{
		{
			Name:        "evil\nListenPort = 1\nPrivateKey = zzzzInjectedzzzzzzzzzzzzzzzzzzzzzzzz=",
			PublicKey:   "pub",
			AddressCidr: "10.240.0.5/32",
			AllowedIps:  "10.240.0.5/32",
		},
	}

	_, wgOnly := renderServerConfig(srv, clients)

	if n := strings.Index(wgOnly, "[Peer]"); n >= 0 {
		if strings.Contains(wgOnly[:n], "zzzzInjected") || strings.Contains(wgOnly[:n], "ListenPort = 1\nPrivate") {
			t.Fatalf("client-supplied content reached the [Interface] section:\n%s", wgOnly)
		}
	}
	// the server's own interface keys survive unmodified
	if !strings.Contains(wgOnly, "PrivateKey = aAAACAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\nListenPort = 51820\n\n[Peer]") {
		t.Fatalf("server interface keys altered by client payload:\n%s", wgOnly)
	}
	// injected junk sits after the [Peer] header, where wg's parser rejects
	// it outright rather than applying a mutated config
	if !strings.Contains(wgOnly[strings.Index(wgOnly, "[Peer]"):], "zzzzInjected") {
		t.Fatalf("expected injected text confined after [Peer]:\n%s", wgOnly)
	}
}

// ---- Per-client preshared key (#44) ----

// The PSK line must appear in BOTH renders (full wg-quick conf AND the
// wg-only syncconf payload): the on-disk conf and the live payload are
// built from the same [Peer] block, and a syncconf payload missing the
// line would leave the OLD key live (syncconf only sends present
// attributes). Table-driven: present, absent, and the position relative
// to the other peer keys.
func TestRenderServerConfig_PresharedKey(t *testing.T) {
	psk := "QaJdMO9zGA+mS+sKABCwrJXM+IJC+NariMtpmuXQ3pY="

	tests := []struct {
		name    string
		psk     *string
		wantKey bool // expect a PresharedKey line
	}{
		{"psk set emits the line", &psk, true},
		{"psk nil omits the line", nil, false},
		{"psk empty string omits the line", owned(""), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testutil.NewTestDB(t)
			srv := testServer("wg9")
			clients := []domain.Client{
				{Name: "phone", PublicKey: "phonePub", AddressCidr: "10.240.0.5/32",
					AllowedIps: "10.240.0.5/32", PresharedKey: tt.psk, Keepalive: 25},
			}

			full, wgOnly := renderServerConfig(srv, clients)

			for label, conf := range map[string]string{"full": full, "wgOnly": wgOnly} {
				has := strings.Contains(conf, "PresharedKey = ")
				if has != tt.wantKey {
					t.Fatalf("%s: PresharedKey presence = %v, want %v:\n%s", label, has, tt.wantKey, conf)
				}
				if tt.wantKey && !strings.Contains(conf, "PresharedKey = "+psk) {
					t.Fatalf("%s: PresharedKey value wrong:\n%s", label, conf)
				}
			}

			// the PSK line must sit INSIDE the peer block, between the
			// PublicKey and PersistentKeepalive lines (wg's parser is
			// order-tolerant, but keeping the render deterministic makes
			// the drift check's byte-compare stable)
			if tt.wantKey {
				kp := strings.Index(full, "PresharedKey = ")
				pub := strings.Index(full, "PublicKey = phonePub")
				ka := strings.Index(full, "PersistentKeepalive = 25")
				if !(pub < kp && kp < ka) {
					t.Fatalf("PresharedKey not between PublicKey and PersistentKeepalive:\n%s", full)
				}
			}
		})
	}
}

// A peer with a PSK and one without must render independently: the PSK
// line is per-peer, never server-wide.
func TestRenderServerConfig_PresharedKeyIsPerPeer(t *testing.T) {
	testutil.NewTestDB(t)
	psk := "9kw2J1GeP6Tf9GVh7WPE+FOt7pgIBMzrmh0V2LMfZxY="
	srv := testServer("wg9")
	clients := []domain.Client{
		{Name: "withpsk", PublicKey: "pskPub", AddressCidr: "10.240.0.5/32",
			AllowedIps: "10.240.0.5/32", PresharedKey: &psk},
		{Name: "withoutpsk", PublicKey: "nopskPub", AddressCidr: "10.240.0.6/32",
			AllowedIps: "10.240.0.6/32"},
	}

	full, _ := renderServerConfig(srv, clients)

	// exactly one PresharedKey line in the whole file
	if n := strings.Count(full, "PresharedKey = "); n != 1 {
		t.Fatalf("PresharedKey lines = %d, want 1:\n%s", n, full)
	}
	// and it belongs to the right peer block
	idx := strings.Index(full, "PresharedKey = ")
	blockStart := strings.LastIndex(full[:idx], "[Peer]")
	blockEnd := strings.Index(full[idx:], "[Peer]")
	if blockEnd < 0 {
		blockEnd = len(full)
	} else {
		blockEnd += idx
	}
	peerBlock := full[blockStart:blockEnd]
	if !strings.Contains(peerBlock, "pskPub") {
		t.Fatalf("PSK rendered under the wrong peer:\n%s", peerBlock)
	}
}
