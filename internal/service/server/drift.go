// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package server

import (
	"fmt"
	"log"
	"net"
	"os"
	"strings"

	"nullguard/internal/domain"
	"nullguard/internal/pkg/constants"
	"nullguard/internal/repository"
)

// Config drift detection (#5): the DB row is the single source of intent,
// the on-disk <iface>.conf is a derived artifact, and the running interface
// is the actual state. This file only MEASURES divergence and classifies
// it — it never fixes anything (the existing Deploy/Restart endpoints are
// the reconcile actions), and it never imports hand-edits back into the DB.
//
// Deliberately runs OUTSIDE the per-interface lock: every read is either a
// file read or a read-only `wg` exec, and a check racing a deploy can at
// worst produce one stale badge that clears on the next page load.
// Locking would serialize the whole server page behind every apply for the
// sake of a status label.

// DriftState classifies how far reality is from the DB for one server.
type DriftState string

const (
	// DriftOK: on-disk conf == rendered(DB), and (if running) the live
	// interface matches the DB too.
	DriftOK DriftState = "ok"
	// DriftPending: the on-disk conf differs from (or is missing relative
	// to) what the DB would render. Deploy/start will reconcile it.
	DriftPending DriftState = "pending"
	// DriftDrifted: the conf on disk is current, but the running
	// interface diverges (hand `wg set`, half-failed apply, foreign PSK).
	DriftDrifted DriftState = "drifted"
	// DriftNeverDeployed: the row has never been claimed/deployed, so a
	// missing conf is normal, not pending.
	DriftNeverDeployed DriftState = "never-deployed"
	// DriftUnknown: a read/parse failure — never claim clean on error.
	DriftUnknown DriftState = "unknown"
	// DriftRemote: owned by another instance (#37); the conf and the
	// interface live on that host, so this host cannot judge.
	DriftRemote DriftState = "remote"
)

// DriftResult is the classification for one server: state plus a
// human-readable summary safe to show in the UI. driftDetail contains
// counts and client names only — NEVER conf contents and NEVER key
// material (the private key is inside the dump; it must not leak through
// this summary, logs, or errors).
type DriftResult struct {
	State  DriftState
	Detail string
}

// livePeer is one peer exactly as the running interface reports it, from
// `wg show <iface> dump` (8 tab-separated fields: public key, preshared
// key, endpoint, allowed ips, handshake, rx, tx, persistent keepalive).
type livePeer struct {
	allowedIPs []string // canonical masked CIDRs
	pskSet     bool     // wg prints "(none)" when no PSK is configured
	keepalive  string   // raw field: "off" or seconds
}

// liveInterface is the interface row of the dump (4 fields: private key,
// public key, listen port, fwmark) plus its peers.
type liveInterface struct {
	privateKey string
	listenPort string
	peers      map[string]livePeer
}

// liveInterfaceFromDump runs one `wg show <iface> dump` and parses the
// full picture — the interface key/port AND every peer — from a single
// consistent snapshot (two separate wg calls would read different
// instants). Fails closed: any unparsable line is an error, and the
// caller must classify that as unknown, never clean.
//
// Key-safety rule: the interface row's private key is returned for
// comparison but error paths must NEVER quote the interface row (the
// existing peerAllowedIPsFromDump quotes offending lines with %q; this
// parser must not).
func liveInterfaceFromDump(interfaceName string) (*liveInterface, error) {
	out, err := execWgShowDump(interfaceName)
	if err != nil {
		return nil, fmt.Errorf("wg show %s dump: %w", interfaceName, err)
	}

	live := &liveInterface{peers: make(map[string]livePeer)}
	for i, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		switch {
		case len(fields) == 4:
			// interface row: priv, pub, port, fwmark. Only the first is
			// the live one; keep it, ignore any unexpected extra rows.
			if live.privateKey == "" {
				live.privateKey = strings.TrimSpace(fields[0])
				live.listenPort = strings.TrimSpace(fields[2])
			}
		case len(fields) >= 8 && fields[0] == "public key":
			// defensive: wireguard-tools prints no header rows, but one
			// must never be parsed as a peer
		case len(fields) >= 8:
			live.peers[fields[0]] = livePeer{
				allowedIPs: canonicalAllowedIPs(splitAllowedIPs(fields[3])),
				pskSet:     strings.TrimSpace(fields[1]) != "(none)" && strings.TrimSpace(fields[1]) != "",
				keepalive:  strings.TrimSpace(fields[7]),
			}
		default:
			// the offending line may be an interface row: never echo it
			return nil, fmt.Errorf("wg show %s dump: unexpected line %d (%d tab-separated fields)",
				interfaceName, i, len(fields))
		}
	}
	if live.privateKey == "" {
		return nil, fmt.Errorf("wg show %s dump: no interface row", interfaceName)
	}
	return live, nil
}

// canonicalAllowedIPs masks every parseable CIDR to its network form so
// the desired and live sides compare equal regardless of how each side
// spelled the host bits. Unparseable entries pass through verbatim: they
// will differ from the desired side, which is the safe answer.
func canonicalAllowedIPs(cidrs []string) []string {
	out := make([]string, 0, len(cidrs))
	for _, c := range cidrs {
		_, ipNet, err := net.ParseCIDR(c)
		out = append(out, ipNetString(c, ipNet, err))
	}
	return out
}

// canonicalSet builds a comparable set from a CIDR slice.
func canonicalSet(cidrs []string) map[string]bool {
	set := make(map[string]bool, len(cidrs))
	for _, c := range cidrs {
		set[c] = true
	}
	return set
}

// desiredPeers builds the per-peer picture the DB intends, using the SAME
// builders as conf generation (peersForConf + peerAllowedIPs), so the
// drift check and the renderer can never disagree about what "correct"
// means. AllowedIPs are canonicalized on both sides.
func desiredPeers(clients []domain.Client) map[string]livePeer {
	peers := peersForConf(clients)
	out := make(map[string]livePeer, len(peers))
	for _, c := range peers {
		keepalive := "off"
		if c.Keepalive > 0 {
			keepalive = fmt.Sprintf("%d", c.Keepalive)
		}
		out[c.PublicKey] = livePeer{
			allowedIPs: canonicalAllowedIPs(splitAllowedIPs(peerAllowedIPs(c))),
			pskSet:     false, // nullGuard never sets preshared keys
			keepalive:  keepalive,
		}
	}
	return out
}

// diffLive compares the live interface against the DB's intent and
// returns human-safe findings (names and counts, never key material).
func diffLive(server domain.Server, live *liveInterface, clients []domain.Client) []string {
	var findings []string
	desired := desiredPeers(clients)

	var missing, extra []string
	for pub := range desired {
		if _, ok := live.peers[pub]; !ok {
			missing = append(missing, clientName(clients, pub))
		}
	}
	for pub := range live.peers {
		if _, ok := desired[pub]; !ok {
			extra = append(extra, "one not managed by nullGuard")
		}
	}
	if len(missing) > 0 {
		findings = append(findings, fmt.Sprintf("%d peer(s) missing from the running server: %s",
			len(missing), strings.Join(missing, ", ")))
	}
	if len(extra) > 0 {
		findings = append(findings, fmt.Sprintf("%d peer(s) on the running server %s",
			len(extra), "that nullGuard did not add"))
	}

	for pub, want := range desired {
		got, ok := live.peers[pub]
		if !ok {
			continue
		}
		if !sameCidrSet(canonicalSet(want.allowedIPs), canonicalSet(got.allowedIPs)) {
			findings = append(findings, fmt.Sprintf("routed addresses differ for %s", clientName(clients, pub)))
		}
		if got.keepalive != want.keepalive {
			findings = append(findings, fmt.Sprintf("keepalive differs for %s", clientName(clients, pub)))
		}
		if got.pskSet {
			// nullGuard never sets PSKs, so any live PSK was injected
			// out-of-band — always drift worth surfacing.
			findings = append(findings, fmt.Sprintf("a preshared key is set on %s that nullGuard did not add",
				clientName(clients, pub)))
		}
	}

	if strings.TrimSpace(server.PrivateKey) != live.privateKey {
		findings = append(findings, "the running server uses a different private key than the database")
	}
	if fmt.Sprintf("%d", server.Port) != live.listenPort {
		findings = append(findings, fmt.Sprintf("listen port differs (running %s, database %d)", live.listenPort, server.Port))
	}
	return findings
}

// clientName maps a public key back to its client name for the summary;
// falls back to a truncated key prefix (never the full key) if the row
// is gone (peer still live, row deleted between fetches).
func clientName(clients []domain.Client, publicKey string) string {
	for _, c := range clients {
		if c.PublicKey == publicKey {
			return c.Name
		}
	}
	if len(publicKey) > 8 {
		return publicKey[:8] + "…"
	}
	return publicKey
}

// CheckServerDrift classifies how far this host's on-disk conf and
// running interface are from the DB row. Read-only; never takes the
// per-interface lock (see file comment).
func CheckServerDrift(server domain.Server) DriftResult {
	// #37: the conf and the interface live on the owning host; this host
	// physically cannot judge them.
	if !IsLocalHost(server) {
		return DriftResult{State: DriftRemote}
	}

	serverConfigPath, err := getNormalizedServerConfigPath()
	if err != nil {
		return DriftResult{State: DriftUnknown, Detail: "config path is not readable"}
	}
	confPath := serverConfigPath + server.InterfaceName + constants.WgServerConfExt

	clients, err := repository.FetchServerClientsList(server)
	if err != nil {
		// A partial client picture must not classify anything: an empty
		// list from an error would read as "no peers desired" and call a
		// working server drifted.
		return DriftResult{State: DriftUnknown, Detail: "clients could not be read"}
	}

	// Check A: rendered(DB) vs the file on disk.
	expected, _ := renderServerConfig(server, peersForConf(clients))
	onDisk, readErr := os.ReadFile(confPath)
	if readErr != nil {
		if !os.IsNotExist(readErr) {
			return DriftResult{State: DriftUnknown, Detail: "config file could not be read"}
		}
		// Missing conf: distinguish "never deployed" (normal) from
		// "pending" (UpdateServerIfInactiveLocked deletes the conf on
		// every edit of a stopped server; out-of-band starts could load
		// a stale one, so an owned-but-missing file is still pending).
		if server.HostedOn == nil {
			return DriftResult{State: DriftNeverDeployed}
		}
		return DriftResult{State: DriftPending,
			Detail: "no config file on disk; Deploy/start will create it from the database"}
	}

	// A torn read is possible when an apply lands mid-check (even though
	// WriteToFile is now atomic, an old file could still be replaced by
	// an older build): re-read once before reporting.
	if string(onDisk) != expected {
		onDisk, readErr = os.ReadFile(confPath)
		if readErr != nil {
			return DriftResult{State: DriftUnknown, Detail: "config file could not be read"}
		}
	}

	// A conf mode looser than 0600 holds the private key world-readable:
	// surface it as pending (re-deploy's atomic write normalizes the
	// mode; os.WriteFile alone never would).
	if info, statErr := os.Stat(confPath); statErr == nil && info.Mode().Perm()&0777 > 0600 {
		return DriftResult{State: DriftPending,
			Detail: fmt.Sprintf("config file permissions are looser than 0600 (%o)", info.Mode().Perm())}
	}

	diskMatches := string(onDisk) == expected

	// Check B: DB vs the running interface, from ONE dump snapshot.
	isActive, err := IsServerActive(server)
	if err != nil {
		if !diskMatches {
			return DriftResult{State: DriftPending, Detail: "config file is out of step with the database"}
		}
		return DriftResult{State: DriftUnknown, Detail: "server status could not be read"}
	}

	if isActive {
		live, err := liveInterfaceFromDump(server.InterfaceName)
		if err != nil {
			// fail closed: the dump is unreadable (or was a restart
			// window) — classify from what we DO know, never clean
			if !diskMatches {
				return DriftResult{State: DriftPending, Detail: "config file is out of step with the database"}
			}
			log.Printf("Drift check for %s: live interface read failed: %v", server.InterfaceName, err)
			return DriftResult{State: DriftUnknown, Detail: "running interface could not be read (it may have just restarted; refresh)"}
		}
		liveFindings := diffLive(server, live, clients)
		if !diskMatches {
			// pending wins (restart reconciles both), but the detail must
			// say whether a tunnel-dropping restart is actually needed:
			// a disk-only difference with a live interface already in
			// sync means the next start applies the rest on its own.
			detail := "the config file is out of step with the database"
			if len(liveFindings) == 0 {
				detail += "; the running server already matches, so starting it applies the rest"
			} else {
				detail += "; and the running server differs: " + strings.Join(liveFindings, "; ")
			}
			return DriftResult{State: DriftPending, Detail: detail}
		}
		if len(liveFindings) > 0 {
			return DriftResult{State: DriftDrifted,
				Detail: "the running server differs from the database: " + strings.Join(liveFindings, "; ")}
		}
	}

	if !diskMatches {
		return DriftResult{State: DriftPending, Detail: "the config file is out of step with the database"}
	}
	return DriftResult{State: DriftOK}
}
