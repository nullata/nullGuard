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
