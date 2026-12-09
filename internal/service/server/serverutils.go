// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package server

import (
	"bytes"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"strconv"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/config"
	"nullguard/internal/pkg/constants"
	"nullguard/internal/pkg/validation"
	"nullguard/internal/repository"
	utils "nullguard/internal/service/wireguard"
)

var postUpTemplate = `PostUp = iptables -A FORWARD -i %s -j ACCEPT
PostUp = iptables -A FORWARD -o %s -j ACCEPT
PostUp = iptables -t nat -A POSTROUTING -o %s -j MASQUERADE`

var postDownTemplate = `PostDown = iptables -D FORWARD -i %s -j ACCEPT
PostDown = iptables -D FORWARD -o %s -j ACCEPT
PostDown = iptables -t nat -D POSTROUTING -o %s -j MASQUERADE`

const (
	// availableRangeStart begins at 10.240.0.0/24 - high enough to avoid
	// conflicts with common private networks that clients might already use
	// (e.g., 10.0.0.0/8, 10.1.0.0/16, etc.)
	availableRangeStart = 240
)

// Sentinel errors for interface lifecycle operations, so HTTP handlers can
// distinguish "wrong state" (400) from genuine failures (500).
var (
	ErrServerNotActive = errors.New("server is not currently active")
	ErrServerActive    = errors.New("server is active")
)

// Command-execution seams. These are variables so tests can stub wg/wg-quick/ip
// execution without root, real interfaces, or host network mutation.
var (
	// execWgQuick runs `wg-quick <args...>` and returns captured stderr
	// alongside the command error.
	execWgQuick = func(args ...string) (stderr string, err error) {
		cmd := exec.Command("wg-quick", args...)
		var errBuf bytes.Buffer
		cmd.Stderr = &errBuf
		err = cmd.Run()
		return errBuf.String(), err
	}

	// execIPLinkDelete runs `ip link delete <iface>` (last-resort teardown).
	execIPLinkDelete = func(iface string) (stderr string, err error) {
		cmd := exec.Command("ip", "link", "delete", iface)
		var errBuf bytes.Buffer
		cmd.Stderr = &errBuf
		err = cmd.Run()
		return errBuf.String(), err
	}

	// execWgShowInterfaces runs `wg show interfaces` and returns the
	// whitespace-separated list of live WireGuard interface names.
	execWgShowInterfaces = func() (stdout string, err error) {
		cmd := exec.Command("wg", "show", "interfaces")
		var out bytes.Buffer
		cmd.Stdout = &out
		err = cmd.Run()
		return out.String(), err
	}

	// execWgShowPrivateKey runs `wg show <iface> private-key` and returns
	// the interface's private key line. Used only by the startup ownership
	// adoption (#37) to confirm a live interface really belongs to the row
	// being adopted; the value is compared, never logged.
	execWgShowPrivateKey = func(interfaceName string) (stdout string, err error) {
		cmd := exec.Command("wg", "show", interfaceName, "private-key")
		var out bytes.Buffer
		cmd.Stdout = &out
		err = cmd.Run()
		return out.String(), err
	}

	// execWgShowDump runs `wg show <iface> dump` and returns the raw
	// tab-separated peer table. dump always prints the real key values
	// (WG_HIDE_KEYS only masks the pretty-printing show output —
	// wireguard-tools show.c: dump_print uses key(), masked_key() is
	// pretty_print-only), so this output contains secrets: it must never
	// be logged verbatim. The explicit env below defends against a
	// patched/vendored `wg` that might honor WG_HIDE_KEYS on dump anyway.
	execWgShowDump = func(interfaceName string) (stdout string, err error) {
		cmd := exec.Command("wg", "show", interfaceName, "dump")
		cmd.Env = append(os.Environ(), "WG_HIDE_KEYS=never")
		var out bytes.Buffer
		cmd.Stdout = &out
		err = cmd.Run()
		return out.String(), err
	}

	// execWgSet runs `wg set <args...>` and returns captured stderr.
	// Used for the PSK clear pass (`peer <pub> preshared-key /dev/null`);
	// a PSK value must never go on argv (it would show in ps), which is
	// why removal is expressed as an empty-file argument per wg(8).
	execWgSet = func(args ...string) (stderr string, err error) {
		cmd := exec.Command("wg", append([]string{"set"}, args...)...)
		var errBuf bytes.Buffer
		cmd.Stderr = &errBuf
		err = cmd.Run()
		return errBuf.String(), err
	}

	// execWgSyncConf runs `wg syncconf <iface> /dev/stdin` with conf piped
	// to stdin. syncconf reconciles the interface against the payload
	// atomically — added/changed peers are applied, and any peer NOT in the
	// payload is REMOVED — without touching handshakes, addresses, or
	// wg-quick's routing (the [Interface] section is limited to native wg
	// keys; wg-quick-only keys make wg reject the whole file). The payload
	// therefore has to be the wgOnly render from renderServerConfig; the
	// on-disk full conf (with Address/PostUp/PostDown) would be rejected.
	// Fails if the interface does not exist ("No such device"): callers must
	// hold the per-interface lock and check IsServerActive before calling.
	execWgSyncConf = func(interfaceName, conf string) (stderr string, err error) {
		cmd := exec.Command("wg", "syncconf", interfaceName, "/dev/stdin")
		cmd.Stdin = strings.NewReader(conf)
		var errBuf bytes.Buffer
		cmd.Stderr = &errBuf
		err = cmd.Run()
		return errBuf.String(), err
	}
)

// fetches the WAN IP address of the local system
func getWANAddress() (string, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get("https://api.ipify.org?format=text")
	if err != nil {
		return "", fmt.Errorf("failed to fetch WAN IP address: %w", err)
	}
	defer response.Body.Close()

	// read the response body
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return "", fmt.Errorf("failed to read response body: %w", err)
	}

	// trim and return the ip address as a string
	return strings.TrimSpace(string(body)), nil
}

// gets the default network interface name based on common criteria
func getDefaultInterface() (string, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return "", fmt.Errorf("failed to get network interfaces: %w", err)
	}

	for _, iface := range interfaces {
		// check if the interface is up and supports broadcast
		if iface.Flags&net.FlagUp != 0 && iface.Flags&net.FlagBroadcast != 0 {
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}

			// check if the interface has an IPv4 address
			for _, addr := range addrs {
				if ipNet, ok := addr.(*net.IPNet); ok && !ipNet.IP.IsLoopback() && ipNet.IP.To4() != nil {
					return iface.Name, nil
				}
			}
		}
	}

	return "", fmt.Errorf("default interface not found")
}

func findNextAvailableServerCIDR(serverList []domain.Server) (string, error) {
	usedAddresses := make(map[string]bool)
	for _, server := range serverList {
		usedAddresses[server.Address] = true
	}

	// sort the list of used addresses by the second octet to handle CIDR ranges properly
	for i := availableRangeStart; i <= 255; i++ {
		newCIDR := fmt.Sprintf("10.%d.0.1/24", i)
		if !usedAddresses[newCIDR] {
			return newCIDR, nil
		}
	}

	// ff no available address is found, wrap to the lower range (10.139.x.x and below)
	for i := availableRangeStart - 1; i >= 0; i-- {
		newCIDR := fmt.Sprintf("10.%d.0.1/24", i)
		if !usedAddresses[newCIDR] {
			return newCIDR, nil
		}
	}

	return "", fmt.Errorf("no available CIDR address found")
}

func findNextAvailableServerPort(serverList []domain.Server) int {
	usedPorts := make(map[int]bool)
	for _, server := range serverList {
		usedPorts[server.Port] = true
	}

	// start searching from the highest port + 1
	portList := []int{}
	for port := range usedPorts {
		portList = append(portList, port)
	}
	sort.Ints(portList)
	startPort := portList[len(portList)-1] + 1

	for {
		if !usedPorts[startPort] {
			return startPort
		}
		startPort++
	}
}

// find the first available values for interface name, port, and address CIDR
func FindAvailableServerAttributes(serverList []domain.Server) (int, string, error) {
	// find available port number
	nextPort := findNextAvailableServerPort(serverList)

	// gind available address CIDR
	nextAddress, err := findNextAvailableServerCIDR(serverList)
	if err != nil {
		return 0, "", err
	}

	return nextPort, nextAddress, nil
}

// getNormalizedServerConfigPath retrieves and normalizes the server config path.
// Returns the path with a trailing slash, or an error if the path is invalid.
func getNormalizedServerConfigPath() (string, error) {
	serverConfigPath := config.GetEnv("WG_SERVER_CONF_PATH", "./")
	isDir, err := utils.IsDirectory(serverConfigPath)
	if err != nil || !isDir {
		return "", err
	}
	// ensure the path ends with a trailing slash
	if string(serverConfigPath[len(serverConfigPath)-1]) != "/" {
		serverConfigPath = serverConfigPath + "/"
	}
	return serverConfigPath, nil
}

// peerAllowedIPs returns the AllowedIPs entries a client contributes to the
// server conf: its own address CIDR plus any exposed LAN CIDRs. Used by both
// conf renderers so the full and wg-only variants can never diverge here.
func peerAllowedIPs(client domain.Client) string {
	allowedIPs := client.AddressCidr
	if client.ExposedLans != nil {
		for _, c := range validation.SplitCidrCsv(*client.ExposedLans) {
			allowedIPs += ", " + c
		}
	}
	return allowedIPs
}

// renderServerConfig renders both server config variants from the same
// (server, clients) data:
//
//   - full: the wg-quick config written to <iface>.conf, byte-identical to
//     what GenerateServerConfig has always produced (golden tests in
//     serverconfig_test.go gate any change).
//   - wgOnly: the same interface minus the wg-quick-only keys (Address,
//     PostUp, PostDown), suitable for `wg syncconf` on a live interface.
//     wg rejects unrecognized wg-quick keys outright, so the stripped
//     variant must never contain them. Peer sections are identical.
//
// Pure: no I/O, so golden tests cover both outputs directly.
func renderServerConfig(server domain.Server, clients []domain.Client) (full string, wgOnly string) {
	// determine the comment value
	var comment = server.Comment
	if len(strings.TrimSpace(comment)) == 0 {
		comment = server.InterfaceName
	}

	// build the server conf str
	postUp := ""
	if server.PostUp != nil {
		postUp = *server.PostUp + "\n"
	}
	postDown := ""
	if server.PostDown != nil {
		postDown = *server.PostDown + "\n"
	}

	// NOTE: deliberately no `SaveConfig = true` (#15). With SaveConfig on,
	// `wg-quick down` persists runtime interface state — including peers
	// added out-of-band with `wg set`, and any PSKs — back into
	// <iface>.conf. The database is the single source of truth: every
	// app-driven start regenerates the conf from it, and persistent peers
	// belong in nullGuard as clients, not in hand-edited conf drift.
	full = fmt.Sprintf(`[Interface]
# %s
Address = %s
%s%sListenPort = %d
PrivateKey = %s
`,
		comment,
		server.Address,
		postUp,
		postDown,
		server.Port,
		server.PrivateKey,
	)

	// wg-quick manages Address/routing/iptables at `up`; `wg syncconf`
	// only understands the native wg keys and rejects wg-quick-only ones,
	// so the sync payload carries just PrivateKey/ListenPort plus peers.
	wgOnly = fmt.Sprintf(`[Interface]
PrivateKey = %s
ListenPort = %d
`,
		server.PrivateKey,
		server.Port,
	)

	for _, client := range clients {
		peer := fmt.Sprintf("\n[Peer]\n# %s\nPublicKey = %s\nAllowedIPs = %s\n",
			client.Name, client.PublicKey, peerAllowedIPs(client))
		// per-client preshared key: same value in the server [Peer]
		// block and the client's own conf (wg matches handshakes on it).
		// Emitted in BOTH the full and wg-only renders so the on-disk
		// conf and the syncconf payload agree.
		if client.HasPresharedKey() {
			peer += fmt.Sprintf("PresharedKey = %s\n", *client.PresharedKey)
		}
		if client.Keepalive > 0 {
			peer += fmt.Sprintf("PersistentKeepalive = %d\n", client.Keepalive)
		}
		full += peer
		wgOnly += peer
	}

	return full, wgOnly
}

// peersForConf filters the client rows down to the peers that belong in a
// generated server config: disabled clients (DisabledAt set) are omitted,
// so their peer is dropped from the on-disk conf and, via syncconf, from
// the live interface — while their row, keys and IP allocation survive in
// the DB for later re-enable.
//
// There must be exactly two callers (GenerateServerConfig and
// ApplyClientChanges), each filtering right after the fetch so BOTH the
// rendered payload and the desired-AllowedIPs set agree. Filtering only
// the render would leave a disabled client's routed LANs in `desired`,
// disagreeing with the live set on every apply and forcing a full restart
// each time.
func peersForConf(clients []domain.Client) []domain.Client {
	peers := make([]domain.Client, 0, len(clients))
	for _, c := range clients {
		if c.IsDisabled() {
			continue
		}
		peers = append(peers, c)
	}
	return peers
}

func GenerateServerConfig(server domain.Server) error {
	serverConfigPath, err := getNormalizedServerConfigPath()
	if err != nil {
		return err
	}

	clients, err := repository.FetchServerClientsList(server)
	if err != nil {
		return fmt.Errorf("failed to fetch clients for server %s: %w", server.InterfaceName, err)
	}
	clients = peersForConf(clients)

	config, _ := renderServerConfig(server, clients)

	// write the configuration to a file
	fullConfigPath := serverConfigPath + server.InterfaceName + constants.WgServerConfExt
	if err := utils.WriteToFile(fullConfigPath, config, 0600); err != nil {
		return err
	}

	return nil
}

// PeerStatus holds connection and traffic data for a single WireGuard peer.
type PeerStatus struct {
	IsConnected   bool
	LastHandshake int64 // unix seconds; 0 if no handshake has occurred
	TransferRx    int64 // bytes received by server (client's upload)
	TransferTx    int64 // bytes sent by server (client's download)
}

// GetPeerStatuses returns connection and traffic info for all peers on the interface.
// A peer is considered connected if its latest WireGuard handshake occurred
// within 3 minutes. WireGuard peers re-handshake roughly every 2 minutes
// during an active session, so a 3-minute window accounts for normal jitter.
// When a peer disconnects, there is no explicit event - the handshake simply
// ages past this threshold and the peer is no longer considered connected.
// Transfer counters are cumulative since the interface was brought up.
func GetPeerStatuses(interfaceName string) map[string]PeerStatus {
	out, err := execWgShowDump(interfaceName)
	if err != nil {
		return map[string]PeerStatus{}
	}

	peers := make(map[string]PeerStatus)
	lines := strings.Split(out, "\n")
	for i, line := range lines {
		if i == 0 || strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 7 {
			continue
		}
		// defensive: wireguard-tools prints no header rows, but never
		// parse one as a peer literally named "public key"
		if fields[0] == "public key" {
			continue
		}

		publicKey := fields[0]
		handshake, _ := strconv.ParseInt(fields[4], 10, 64)
		rx, _ := strconv.ParseInt(fields[5], 10, 64)
		tx, _ := strconv.ParseInt(fields[6], 10, 64)

		peers[publicKey] = PeerStatus{
			IsConnected:   handshake > 0 && time.Since(time.Unix(handshake, 0)) <= 3*time.Minute,
			LastHandshake: handshake,
			TransferRx:    rx,
			TransferTx:    tx,
		}
	}

	return peers
}

func IsServerActive(server domain.Server) (bool, error) {
	// `wg show interfaces` prints just a whitespace-separated list of live
	// WireGuard interface names, which lets us match exactly. Using
	// `wg show` + strings.Contains is fragile: peer comments, public keys,
	// or another interface whose name contains ours (e.g. "wg0" inside
	// "wg01") would produce false positives.
	out, err := execWgShowInterfaces()
	if err != nil {
		return false, fmt.Errorf("Error running wg command: %v", err)
	}

	for _, iface := range strings.Fields(out) {
		if iface == server.InterfaceName {
			return true, nil
		}
	}
	return false, nil
}

// deletes the server configuration file
func DeleteServerConf(server domain.Server) error {
	serverConfigPath, err := getNormalizedServerConfigPath()
	if err != nil {
		return err
	}
	// write the configuration to a file
	fullConfigPath := serverConfigPath + server.InterfaceName + constants.WgServerConfExt
	isDir, err := utils.IsDirectory(fullConfigPath)
	if isDir {
		return fmt.Errorf("Parsed server configuration path %s is a directory", fullConfigPath)
	} else if err != nil {
		return err
	}

	if utils.FileExists(fullConfigPath) {
		if err := utils.DeleteFile(fullConfigPath); err != nil {
			return err
		}
	}

	log.Printf("Server configuration file deleted: %s", fullConfigPath)

	return nil

}

func stopServer(server domain.Server) error {
	// NOTE: callers must hold the per-interface lock (see WithServerLock /
	// StopServerLocked). This function performs the teardown itself.
	//
	// wg-quick down needs the .conf file to tear the interface down cleanly
	// (it runs the PostDown hooks from it). Two failure modes are worth
	// handling explicitly here:
	//
	//   1. Passing just the interface name to `wg-quick down` makes it look
	//      up its default path (/etc/wireguard/<iface>.conf), which is only
	//      right when WG_SERVER_CONF_PATH also points there. startServer
	//      already passes the full config path for the same reason; we do
	//      the same on the down path so both sides stay symmetric.
	//   2. The config file may be missing entirely - typically because
	//      /etc/wireguard was wiped by a container recreation while the
	//      kernel wg0 interface survived. Regenerate from the DB before
	//      calling wg-quick so it has something to read.
	//
	// If wg-quick still fails and the kernel interface is up, fall back to
	// `ip link delete` so the operator isn't stuck with a "running" server
	// they can't stop.
	var fullConfigPath string
	serverConfigPath, pathErr := getNormalizedServerConfigPath()
	if pathErr == nil {
		fullConfigPath = serverConfigPath + server.InterfaceName + constants.WgServerConfExt
		if !utils.FileExists(fullConfigPath) {
			log.Printf("Server config missing at %s; regenerating from DB before stop", fullConfigPath)
			if err := GenerateServerConfig(server); err != nil {
				log.Printf("Failed to regenerate config for %s before stop: %v", server.InterfaceName, err)
			}
		}
	}

	// Prefer the full path so wg-quick reads the same file the app writes;
	// fall back to the bare interface name only if we couldn't resolve one.
	wgQuickTarget := server.InterfaceName
	if fullConfigPath != "" {
		wgQuickTarget = fullConfigPath
	}

	wgQuickStderr, err := execWgQuick("down", wgQuickTarget)
	if err != nil {
		wgQuickErr := wgQuickStderr

		// Last-resort teardown: if the kernel interface is still up, drop it
		// with `ip link delete`. This skips the PostDown hooks (leftover
		// iptables rules will need to be cleaned separately), but it does
		// unblock stop/restart on a mismatched-state server.
		if active, checkErr := IsServerActive(server); checkErr == nil && active {
			log.Printf("wg-quick down failed for %s (%s); falling back to `ip link delete`",
				server.InterfaceName, strings.TrimSpace(wgQuickErr))
			ipStderr, ipErr := execIPLinkDelete(server.InterfaceName)
			if ipErr != nil {
				return fmt.Errorf("failed to stop server %s: wg-quick: %s; ip link delete: %s",
					server.InterfaceName, strings.TrimSpace(wgQuickErr), strings.TrimSpace(ipStderr))
			}
			log.Printf("Server stopped via ip link delete: %s", server.InterfaceName)
			return nil
		}

		return fmt.Errorf("failed to stop server %s: %s", server.InterfaceName, wgQuickErr)
	}

	log.Printf("Server stopped: %s", server.InterfaceName)
	return nil
}

func AutoStartServers() {
	if strings.ToLower(config.GetEnv("AUTO_START_SERVERS", "false")) != "true" {
		return
	}

	servers, err := GetFullServerList()
	if err != nil {
		log.Printf("Auto-start: failed to fetch servers: %v", err)
		return
	}

	// Ownership (#37): an instance auto-starts only servers it owns.
	// Unclaimed rows are claimed atomically here (conditional UPDATE):
	// the first instance to boot claims and starts the server, every
	// other instance sees the foreign claim and skips it — closing the
	// multi-host boot race where two hosts wg-quick-up the same keypair.
	// Claiming in auto-start is also what makes a rebooted single-host
	// install come back after upgrade: after a host reboot no interface
	// is live, so the adoption pass adopts nothing and the rows are
	// NULL; auto-start re-claims them. When ownership is inactive (no
	// usable instance name), every row counts as owned and behavior is
	// exactly pre-#37.
	me := config.InstanceName()
	var owned []domain.Server
	skipped := 0
	for _, srv := range servers {
		if srv.HostedOn != nil && *srv.HostedOn != me {
			skipped++
			continue
		}
		if srv.HostedOn == nil && config.OwnershipActive() {
			ok, err := repository.ClaimServerOwnership(srv.ID, me)
			if err != nil || !ok {
				log.Printf("Auto-start: skipping %s: not claimable (%v)", srv.InterfaceName, err)
				skipped++
				continue
			}
			log.Printf("Auto-start: claimed %s for instance %s", srv.InterfaceName, me)
		}
		owned = append(owned, srv)
	}
	if skipped > 0 {
		log.Printf("Auto-start: skipped %d server(s) hosted on other instance(s)", skipped)
	}
	servers = owned

	if len(servers) == 0 {
		log.Println("Auto-start: no servers found")
		return
	}

	for _, server := range servers {
		err := WithServerLock(server.InterfaceName, func() error {
			if err := GenerateServerConfig(server); err != nil {
				return fmt.Errorf("generate config: %w", err)
			}
			return startServer(server)
		})
		if err != nil {
			log.Printf("Auto-start: failed to start %s: %v", server.InterfaceName, err)
			continue
		}
		log.Printf("Auto-start: started %s", server.InterfaceName)
	}
}

// splitAllowedIPs splits a dump allowed-ips field into bare CIDRs. wg
// separates entries with commas; whitespace is tolerated too. A peer with no
// AllowedIPs prints "(none)", which is an empty list, not an unparseable
// CIDR (that would permanently differ from the desired set and force a
// restart on every apply).
func splitAllowedIPs(field string) []string {
	ips := strings.FieldsFunc(field, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	})
	if len(ips) == 1 && ips[0] == "(none)" {
		return nil
	}
	return ips
}

// pskState is the three-state outcome of parsing a `wg show dump` peer
// row's preshared-key field (field 2). Upstream wireguard-tools' dump
// output always prints the real base64 key or "(none)" — the WG_HIDE_KEYS
// env var only masks the PRETTY-PRINTING show output, never `dump`
// (show.c: dump_print uses key(); only pretty_print calls masked_key(),
// which reads WG_HIDE_KEYS). The unknown state exists for a patched or
// vendored `wg` that prints something else (e.g. "(hidden)"). Drift
// reports it as "unreadable" rather than guessing; the apply path clears
// it when the DB wants no PSK (clearing is idempotent, so that is safe).
type pskState int

const (
	// pskUnset: the peer has no preshared key — field 2 is "(none)" or empty.
	pskUnset pskState = iota
	// pskKnown: field 2 decoded as base64 to exactly 32 bytes — a real key.
	pskKnown
	// pskUnknown: field 2 is neither — value unusable, skip PSK judgments.
	pskUnknown
)

// pskBytes is the raw length of a WireGuard preshared key (32 bytes).
// `wg genpsk` output is base64(32 random bytes) — 44 characters.
const pskBytes = 32

// parsePskField parses a dump peer row's preshared-key field. The raw
// token is returned ONLY for pskKnown (a real key, safe to compare);
// for pskUnknown the token is deliberately dropped — callers log a
// fixed, value-free message and must never echo the field.
func parsePskField(field string) (string, pskState) {
	f := strings.TrimSpace(field)
	if f == "" || f == "(none)" {
		return "", pskUnset
	}
	if raw, err := base64.StdEncoding.DecodeString(f); err == nil && len(raw) == pskBytes {
		return f, pskKnown
	}
	return "", pskUnknown
}

// pskMatches compares the DB's desired PSK against the live one without
// early-exit branching on the value (subtle.ConstantTimeCompare). Both
// sides are fixed-length base64 strings (ConstantTimeCompare's length
// check short-circuits safely: a length difference IS a difference).
// The three states make the judgment explicit: an unknown live state is
// never "no match" — it means "cannot judge", and the caller skips PSK
// findings for that peer. A DB-side known PSK matches only an equal
// live known PSK; a DB-side absent PSK matches only live "(none)".
func pskMatches(wantPSK string, wantState pskState, gotPSK string, gotState pskState) bool {
	if gotState == pskUnknown {
		return true // caller skips the finding; keep this check side-effect free
	}
	if wantState != pskKnown {
		return gotState == pskUnset
	}
	if gotState != pskKnown {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(wantPSK), []byte(gotPSK)) == 1
}

// livePeer is one peer exactly as the running interface reports it, from
// `wg show <iface> dump` (8 tab-separated fields: public key, preshared
// key, endpoint, allowed ips, handshake, rx, tx, persistent keepalive).
type livePeer struct {
	allowedIPs []string // canonical masked CIDRs
	psk        string   // the PSK value when pskKnown, else "" — never logged
	pskState   pskState // three-state parse of dump field 2
	keepalive  string   // raw field: "off" or seconds
}

// String keeps key material out of any formatted output: a test failure
// or log line that prints a livePeer (or a map of them) must never
// surface the preshared key. The psk field prints as a state only.
func (p livePeer) String() string {
	return fmt.Sprintf("livePeer{allowedIPs:%v pskState:%d keepalive:%q}", p.allowedIPs, p.pskState, p.keepalive)
}

// GoString covers the %#v / %+v paths and testify's cmp.Diff, which
// format with GoString rather than String when it exists. Without it, a
// test that dumps a livePeer (or a map of them) on failure would print
// the PSK into the test output.
func (p livePeer) GoString() string { return p.String() }

// liveInterface is the interface row of the dump (4 fields: private key,
// public key, listen port, fwmark) plus its peers.
type liveInterface struct {
	privateKey string
	listenPort string
	peers      map[string]livePeer
}

// liveInterfaceFromDump runs one `wg show <iface> dump` and parses the
// full picture — the interface key/port AND every peer (incl. PSK state)
// — from a single consistent snapshot (two separate wg calls would read
// different instants). Fails closed: any unparsable line is an error,
// and callers must classify that as unknown, never clean.
//
// Key-safety rule: the interface row's private key and the peer PSKs are
// secrets — error paths must NEVER quote the interface or peer rows (the
// peerAllowedIPsFromDump parser once did exactly that; it stays fixed).
func liveInterfaceFromDump(interfaceName string) (*liveInterface, error) {
	out, err := execWgShowDump(interfaceName)
	if err != nil {
		return nil, fmt.Errorf("wg show %s dump: %w", interfaceName, err)
	}
	return parseWgDump(interfaceName, out)
}

// parseWgDump parses the raw dump text into a liveInterface. Pure: no
// exec, no env — testable in isolation.
func parseWgDump(interfaceName, out string) (*liveInterface, error) {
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
			psk, state := parsePskField(fields[1])
			live.peers[fields[0]] = livePeer{
				allowedIPs: canonicalAllowedIPs(splitAllowedIPs(fields[3])),
				psk:        psk,
				pskState:   state,
				keepalive:  strings.TrimSpace(fields[7]),
			}
		default:
			// the offending line may carry an interface private key or
			// a peer PSK: never echo it, report position and shape only
			return nil, fmt.Errorf("wg show %s dump: unexpected line %d (%d tab-separated fields)",
				interfaceName, i, len(fields))
		}
	}
	if live.privateKey == "" {
		return nil, fmt.Errorf("wg show %s dump: no interface row", interfaceName)
	}
	return live, nil
}

// clearPsk removes the preshared keys of the given peers from a live
// interface via `wg set <iface> peer <pub> preshared-key /dev/null` —
// wg(8) documents an empty file as key removal. Called after syncconf,
// which cannot do this itself: syncconf only sends attributes present in
// the payload, so an omitted PresharedKey line leaves the old PSK live
// (wireguard-tools setconf.c: absent = keep). One wg invocation per peer
// keeps the argv readable and the failure attribution exact; the stale
// list is normally empty or length 1. The PSK VALUE never appears in
// argv (it would be visible in `ps`) — only the public key and the
// /dev/null path do.
func clearPsk(interfaceName string, publicKeys ...string) error {
	for _, pub := range publicKeys {
		if pub == "" {
			continue
		}
		if stderr, err := execWgSet(interfaceName, "peer", pub, "preshared-key", "/dev/null"); err != nil {
			// stderr is wg's own message. It cannot contain the PSK we
			// cleared (the value is read from /dev/null, never passed on
			// argv — wg(8) says exactly that), but wg's parser echoes
			// offending config tokens, so scrubToolStderr keeps a
			// malformed key line out of the logs.
			return fmt.Errorf("clearing preshared key of peer: %v: %s", err, scrubToolStderr(stderr))
		}
	}
	return nil
}

// stderrScrubbers redact anything that could be key material from the
// stderr of a wg/wg-quick invocation before it is logged or returned.
//
// wireguard-tools' config parser echoes back the token it choked on. The
// quoting is unusual — a BACKTICK that opens and an APOSTROPHE that
// closes — so the real output looks like:
//
//	Line unrecognized: `PresharedKey=bad-value_x'
//
// (captured from wg v1.0.20250521). Our own generated keys are always
// well-formed 32-byte base64, so this only matters for a tampered or
// hand-edited DB row / conf file — but a DB row is exactly the drift
// scenario this package already treats as hostile input, and a short or
// hyphenated bad value is not base64-alphabet, so the length rule alone
// would not catch it.
//
// Redaction is deliberately crude and value-agnostic: anything after a
// backtick to end of line, base64-ish runs, and single-line quoted
// tokens are replaced. No allowlist of "known good" secrets is needed,
// so an unknown future message shape still gets covered, and every
// pattern stays on one line so a multi-line dump is not blanked out —
// the operator still needs the failure reason.
var stderrScrubbers = []*regexp.Regexp{
	regexp.MustCompile(`[A-Za-z0-9+/]{32,}={0,2}`), // base64-ish key material
	regexp.MustCompile("`[^'\n]*'"),                // wg's `token' echo
	regexp.MustCompile("`[^`\n]*`"),
	regexp.MustCompile(`"[^"\n]*"`),
	regexp.MustCompile(`'[^'\n]*'`),
	regexp.MustCompile("(?m)`[^\n]*$"), // unterminated `token to end of line
}

// scrubToolStderr applies stderrScrubbers; see above.
func scrubToolStderr(stderr string) string {
	s := strings.TrimSpace(stderr)
	for _, re := range stderrScrubbers {
		s = re.ReplaceAllString(s, "[redacted]")
	}
	return s
}

// uncoveredCidrs returns the set of AllowedIPs CIDRs wg-quick would have
// installed explicit routes for: those not contained in the interface's own
// subnet (which already routes connected clients). Client AddressCidrs are
// normally covered by server.Address; exposed-LAN CIDRs are not. `wg
// syncconf` updates the WireGuard routing table but does NOT add or delete
// kernel routes, so a change to this set must go through the full
// wg-quick restart instead of a live sync.
func uncoveredCidrs(server domain.Server, allowedByPeer map[string][]string) map[string]bool {
	_, subnet, err := net.ParseCIDR(server.Address)
	uncovered := make(map[string]bool)
	// A bad server address means we cannot judge coverage at all — treat
	// everything as uncovered so any change triggers the safe restart.
	if err != nil {
		for _, cidrs := range allowedByPeer {
			for _, c := range cidrs {
				uncovered[c] = true
			}
		}
		return uncovered
	}
	for _, cidrs := range allowedByPeer {
		for _, c := range cidrs {
			_, ipNet, perr := net.ParseCIDR(c)
			// Covered iff the interface subnet route already reaches the
			// whole peer network: subnet contains the network base AND is
			// no longer-specific than it (equal CIDR counts as covered).
			// In-subnet client /32s are reachable via the subnet route, so
			// adding/removing one is syncconf-safe; exposed LANs (e.g.
			// 192.168.5.0/24 under a /24 subnet) and 0.0.0.0/0-style
			// broader networks are not. Unparseable: treat as uncovered so
			// any change falls back to the safe full restart.
			//
			// Sets are keyed by the CANONICAL (masked) form: `wg show dump`
			// always prints AllowedIPs masked, while DB strings are stored
			// as the user typed them (host bits set, leading zeros, etc.).
			// Comparing raw strings would see a permanent difference and
			// bounce on every single apply.
			if perr != nil || !subnet.Contains(ipNet.IP) || prefixLen(ipNet) < prefixLen(subnet) {
				uncovered[ipNetString(c, ipNet, perr)] = true
			}
		}
	}
	return uncovered
}

// ipNetString canonicalizes a CIDR for set comparison: the masked network
// form when it parsed, else the raw string (which is already being marked
// uncovered — its only job is to keep the two sets different).
func ipNetString(raw string, ipNet *net.IPNet, err error) string {
	if err != nil || ipNet == nil {
		return raw
	}
	return ipNet.String()
}

func prefixLen(ipNet *net.IPNet) int {
	ones, _ := ipNet.Mask.Size()
	return ones
}

// ApplyResult describes how a client change reached the running server.
type ApplyResult int

const (
	// ApplyNone: no interface operation happened (auto-apply off, the
	// interface is stopped, or the apply was skipped because the server
	// row changed underneath us). The DB row is still saved; the change
	// lands at the next start/restart.
	ApplyNone ApplyResult = iota
	// ApplySynced: peers updated live via `wg syncconf` — no handshakes
	// were dropped.
	ApplySynced
	// ApplyRestarted: the interface went through a full wg-quick
	// stop/start — because the change needed kernel routes only wg-quick
	// manages, or as the fallback when the live peer state could not be
	// read or syncconf failed. The change is live, but all tunnels bounced.
	ApplyRestarted
)

// ApplyClientChanges applies client create/update/delete changes to a
// running interface without dropping anyone's tunnel — the headline of the
// live-peer-sync feature, replacing the old AutoRestartIfEnabled full
// wg-quick bounce.
//
// Flow: gated on the server's AutoRestart flag (kept as the opt-in switch,
// same column, stricter behavior); under the per-interface lock, if the
// interface is not running there is nothing to apply (the change lands at
// next deploy). Otherwise the on-disk <iface>.conf is regenerated from the
// DB (keeping it current for the next restart) and the wg-only payload is
// applied via `wg syncconf`, which adds/updates/removes peers atomically
// while existing handshakes, addresses, and iptables state survive.
//
// Fallbacks keep the dangerous edges contained:
//   - syncconf never touches kernel routes, so if the set of AllowedIPs
//     CIDRs outside the interface subnet changes (a client's exposedLans
//     added/removed), the change instead goes through the full wg-quick
//     restart so routing stays correct;
//   - syncconf silently REMOVES every peer missing from the payload, so if
//     the peer picture cannot be read reliably (dump failure) the safe
//     full restart runs instead. Conf generation/fetch errors abort before
//     any exec — an empty client list caused by an error must never sync;
//   - if syncconf itself fails on the (known-active) interface, the full
//     restart runs so the change is still applied.
//
// ApplyNone with a nil error means the flag is off or the interface is
// down: the DB change is committed and will take effect at the next
// restart. Errors are returned for the handler to surface in its message.
func ApplyClientChanges(serverID int) (ApplyResult, error) {
	return applyClientChanges(serverID, false)
}

// ApplyClientChangesForced applies client changes to a running interface
// regardless of the server's AutoRestart flag. Used for the enable/disable
// toggle: revoking a client's access is a security action, so "disabled"
// must mean disabled now, not at some future restart — the flag stays an
// opt-in for routine create/update/delete batching, never an opt-out for
// revoke. (A stopped interface still yields ApplyNone: there is nothing
// running to revoke.)
func ApplyClientChangesForced(serverID int) (ApplyResult, error) {
	return applyClientChanges(serverID, true)
}

func applyClientChanges(serverID int, force bool) (ApplyResult, error) {
	server, err := GetServerByID(serverID)
	if err != nil {
		return ApplyNone, fmt.Errorf("failed to fetch server: %w", err)
	}

	// Ownership (#37): never syncconf a foreign-owned row. The client
	// services already 409 foreign mutations, so this is defense in depth —
	// but without it, a stale local interface of the same name could be fed
	// the owning host's keypair via syncconf.
	if err := AssertServerOwnership(server); err != nil {
		return ApplyNone, err
	}

	if !force && !server.AutoRestart {
		return ApplyNone, nil
	}
	outerInterface := server.InterfaceName
	var result ApplyResult

	err = WithServerLock(outerInterface, func() error {
		// Re-read the server row INSIDE the lock: between the outer read
		// and lock acquisition the row may have been updated (new port or
		// keypair via stop -> update -> deploy) or deleted. Applying from
		// the stale copy would push an outdated PrivateKey/ListenPort onto
		// the live interface via syncconf and break every client.
		server, err := GetServerByID(serverID)
		if err != nil {
			log.Printf("Live apply for %d: server row no longer readable, skipping apply: %v", serverID, err)
			return nil
		}
		// #37: the outer assert ran against the pre-lock copy; the owner
		// may have moved since. Never syncconf a foreign-owned row.
		if err := AssertServerOwnership(server); err != nil {
			return err
		}
		if server.InterfaceName != outerInterface {
			log.Printf("Live apply for %d: interface changed %s -> %s mid-request, skipping apply", serverID, outerInterface, server.InterfaceName)
			return nil
		}
		if !force && !server.AutoRestart {
			return nil
		}

		// active check inside the lock: a stop landing between this check
		// and the syncconf would make syncconf fail on a dead interface at
		// best and reopen the #18 interleave class at worst
		isActive, err := IsServerActive(server)
		if err != nil {
			return fmt.Errorf("failed to check server status: %w", err)
		}
		if !isActive {
			// Forced (revoke) path: still bring the on-disk conf in step
			// with the DB. Every app-driven start regenerates it anyway,
			// but an out-of-band `wg-quick up` / systemd unit would load
			// whatever file is on disk — a revoked peer must not sneak
			// back through that door. Non-forced callers keep the old
			// no-write behavior (the conf lands at next deploy).
			if force {
				return GenerateServerConfig(server)
			}
			return nil
		}

		clients, err := repository.FetchServerClientsList(server)
		if err != nil {
			// never sync on a possibly-empty/partial list: syncconf
			// removes every live peer missing from the payload
			return fmt.Errorf("failed to fetch clients for server %s: %w", server.InterfaceName, err)
		}
		// disabled clients are dropped from BOTH the payload and the
		// desired-AllowedIPs set (see peersForConf)
		clients = peersForConf(clients)

		full, wgOnly := renderServerConfig(server, clients)

		// keep the on-disk conf in step with the DB so the next wg-quick
		// start sees the same peers. Written before the live update: if
		// the update below fails, the file matches the DB and the state
		// is self-healing at the next start (a future drift detector
		// would flag it as "pending changes", which is correct).
		serverConfigPath, err := getNormalizedServerConfigPath()
		if err != nil {
			return err
		}
		fullConfigPath := serverConfigPath + server.InterfaceName + constants.WgServerConfExt
		if err := utils.WriteToFile(fullConfigPath, full, 0600); err != nil {
			return err
		}

		// One dump read, shared by both decisions below (routed-CIDR
		// change detection AND the PSK clear pass): a second read would
		// be a different instant and could double-count or miss a peer.
		live, err := liveInterfaceFromDump(server.InterfaceName)
		if err != nil {
			log.Printf("Live sync for %s: peer read failed (%v); falling back to full restart", server.InterfaceName, err)
			if rerr := restartServer(server); rerr != nil {
				return rerr
			}
			result = ApplyRestarted // change is live via the bounce
			return nil
		}

		// live allowed-ips per peer, in the raw-split form uncoveredCidrs
		// expects (the parser canonicalizes; uncoveredCidrs masks itself).
		liveIPs := make(map[string][]string, len(live.peers))
		for pub, p := range live.peers {
			liveIPs[pub] = p.allowedIPs
		}

		desired := make(map[string][]string, len(clients))
		desiredPsk := make(map[string]string, len(clients)) // pubkey -> PSK value ("" = none wanted)
		for _, c := range clients {
			// same splitter as the live side, so both sets are built
			// from bare CIDRs (peerAllowedIPs joins with ", ")
			desired[c.PublicKey] = splitAllowedIPs(peerAllowedIPs(c))
			if c.HasPresharedKey() {
				desiredPsk[c.PublicKey] = *c.PresharedKey
			}
		}

		if !sameCidrSet(uncoveredCidrs(server, liveIPs), uncoveredCidrs(server, desired)) {
			log.Printf("Live sync for %s: routed (out-of-subnet) AllowedIPs changed; full restart required", server.InterfaceName)
			if rerr := restartServer(server); rerr != nil {
				return rerr
			}
			result = ApplyRestarted // change is live via the bounce
			return nil
		}

		if stderr, err := execWgSyncConf(server.InterfaceName, wgOnly); err != nil {
			// The interface is known active (checked under this lock), so
			// a syncconf failure means the tool itself misbehaved (e.g. an
			// old wireguard-tools without syncconf). Fall back to the full
			// restart rather than leave the change unapplied, as the
			// pre-1.6.0 auto-restart would have applied it.
			log.Printf("Live sync for %s: syncconf failed (%v: %s); falling back to full restart",
				server.InterfaceName, err, scrubToolStderr(stderr))
			if rerr := restartServer(server); rerr != nil {
				return fmt.Errorf("syncconf on %s failed (%s) and fallback restart failed: %w",
					server.InterfaceName, scrubToolStderr(stderr), rerr)
			}
			result = ApplyRestarted // change is live via the bounce
			return nil
		}
		result = ApplySynced

		// PSK clear pass. `wg syncconf` only sends attributes present in
		// the payload: dropping the PresharedKey line from a peer's block
		// leaves the old PSK LIVE on the interface (wireguard-tools
		// setconf.c: absent = keep; only peers missing from the payload
		// are removed). So after syncing, every peer that is STILL in the
		// payload (a live client) but whose DB row wants NO PSK (client's
		// PSK just disabled) must be cleared explicitly:
		// `wg set <iface> peer <pub> preshared-key /dev/null` (wg(8): an
		// empty file removes the key). The PSK value never touches argv —
		// only the public key does.
		//
		// The comparison is deliberately NOT "live PSK != desired PSK":
		// `live` is the pre-syncconf snapshot, and syncconf has already
		// written the new key by this point. A regenerate (live=old,
		// DB=new) is handled by the payload itself, and clearing there
		// would delete the key we just set. A deleted client is handled by
		// syncconf removing the peer outright — issuing `wg set` for it
		// would target a peer that no longer exists. So the only case left
		// is "peer survives, key must go". Peers whose dump PSK field is
		// pskUnknown (a value we cannot parse — should never happen with
		// upstream wg) are left alone and logged value-free rather than
		// acted on blindly; the drift detector will surface them.
		surviving := make(map[string]bool, len(clients))
		for _, c := range clients {
			surviving[c.PublicKey] = true
		}
		// pskUnknown peers are included: clearing is idempotent, so an
		// unreadable state that the DB says should be empty gets cleared.
		stale := make([]string, 0, len(live.peers))
		for pub, p := range live.peers {
			if p.pskState != pskUnset && surviving[pub] && desiredPsk[pub] == "" {
				stale = append(stale, pub)
			}
		}
		if len(stale) > 0 {
			if cerr := clearPsk(server.InterfaceName, stale...); cerr != nil {
				// The conf is on disk and the peers are synced except for
				// these stale PSKs; a full restart is the safe reconcile
				// (wg-quick down/up rebuilds the peer set from the fresh
				// conf, and starts clean without any PSK).
				log.Printf("Live sync for %s: PSK clear failed (%v); falling back to full restart", server.InterfaceName, cerr)
				if rerr := restartServer(server); rerr != nil {
					return fmt.Errorf("PSK clear on %s failed (%v) and fallback restart failed: %w",
						server.InterfaceName, cerr, rerr)
				}
				result = ApplyRestarted
			} else {
				log.Printf("Live sync for %s: cleared stale preshared key(s) on %d peer(s)", server.InterfaceName, len(stale))
			}
		}
		return nil
	})
	if err != nil {
		return ApplyNone, err
	}
	return result, nil
}

func sameCidrSet(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

// SetAutoRestart updates the auto-restart flag for a server
func SetAutoRestart(serverID int, enabled bool) error {
	server, err := GetServerByID(serverID)
	if err != nil {
		return fmt.Errorf("failed to fetch server: %w", err)
	}
	// Ownership (#37): the flag drives this host's live-apply behaviour,
	// so a foreign-owned row must not be edited from here. The write is a
	// column-scoped, owner-conditioned UPDATE — the row may be claimed or
	// reassigned between this read and the UPDATE.
	if err := AssertServerOwnership(server); err != nil {
		return err
	}
	ok, err := repository.UpdateServerColumns(server.ID, config.InstanceName(),
		map[string]interface{}{"auto_restart": enabled})
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	return explainLostWrite(int(server.ID))
}

// restartServer performs stop -> regenerate config -> start. The
// caller must hold the per-interface lock.
func restartServer(server domain.Server) error {
	if err := stopServer(server); err != nil {
		return fmt.Errorf("stop: %w", err)
	}
	if err := GenerateServerConfig(server); err != nil {
		return fmt.Errorf("generate config: %w", err)
	}
	if err := startServer(server); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	return nil
}

// DeployServerLocked generates the server config and starts the interface as
// one atomic, per-interface-locked operation. Ownership (#37): a foreign-owned
// row is refused before anything happens, and an unclaimed row is claimed by
// this instance inside the lock, so claim + wg-quick up are one local
// critical section and the conditional UPDATE serializes claims across
// instances. If the start itself fails, the claim is deliberately KEPT: the
// operator fixes the bad key/config on THIS host, and foreign instances stay
// out; a release endpoint (or reassign) is the explicit way to move it.
func DeployServerLocked(server domain.Server) error {
	if err := AssertServerOwnership(server); err != nil {
		return err
	}
	return WithServerLock(server.InterfaceName, func() error {
		// wasUnclaimed distinguishes a FRESH claim from a re-deploy on a
		// row we already own: if wg-quick up then fails outright (bad key,
		// port clash, missing tools), a fresh claim is handed back so
		// another host is not locked out by a failed first attempt on this
		// one — nothing was started here, so there is nothing of ours to
		// protect. A failed re-deploy of an already-owned row keeps the
		// claim (fix the config here; that's the sticky-claim default).
		wasUnclaimed := server.HostedOn == nil
		if err := ClaimOwnership(server); err != nil {
			return err
		}
		if err := GenerateServerConfig(server); err != nil {
			if wasUnclaimed {
				releaseAfterFailedDeploy(server)
			}
			return fmt.Errorf("failed to generate server config: %w", err)
		}
		if err := startServer(server); err != nil {
			if wasUnclaimed {
				releaseAfterFailedDeploy(server)
			}
			return err
		}
		return nil
	})
}

// releaseAfterFailedDeploy undoes a claim taken moments ago by a deploy
// that then failed before any interface existed (#37). Best-effort: a
// release error only logs; the operator still has reassign-server.
func releaseAfterFailedDeploy(server domain.Server) {
	if err := ReleaseOwnership(server); err != nil {
		log.Printf("Deploy of %s failed and the fresh claim could not be released: %v "+
			"(reassign via POST /api/v1/reassign-server if needed)", server.InterfaceName, err)
		return
	}
	log.Printf("Deploy of %s failed before the interface came up; released the fresh claim", server.InterfaceName)
}

// StopServerLocked stops the interface if active, under the per-interface
// lock. Returns ErrServerNotActive when the interface is not running, and
// ErrServerOwnedByOtherInstance when the row belongs to another instance
// (#37: stopping here would take down a wg interface that is not this
// host's, or claim success for an interface we cannot even see).
func StopServerLocked(server domain.Server) error {
	if err := AssertServerOwnership(server); err != nil {
		return err
	}
	return WithServerLock(server.InterfaceName, func() error {
		isActive, err := IsServerActive(server)
		if err != nil {
			return fmt.Errorf("failed to check server status: %w", err)
		}
		if !isActive {
			return ErrServerNotActive
		}
		return stopServer(server)
	})
}

// RestartServerLocked restarts a running interface under the per-interface
// lock: the active check, stop, config regeneration and start all happen
// atomically with respect to other lifecycle operations on this interface.
// Returns ErrServerNotActive when the interface is not running and
// ErrServerOwnedByOtherInstance when owned elsewhere (#37).
func RestartServerLocked(server domain.Server) error {
	if err := AssertServerOwnership(server); err != nil {
		return err
	}
	return WithServerLock(server.InterfaceName, func() error {
		isActive, err := IsServerActive(server)
		if err != nil {
			return fmt.Errorf("failed to check server status: %w", err)
		}
		if !isActive {
			return ErrServerNotActive
		}
		return restartServer(server)
	})
}

// DeleteServerIfInactiveLocked removes the server's clients, its row, and
// its <iface>.conf as one critical section under the per-interface lock.
// The inactive check runs inside the lock, so a concurrent deploy cannot
// start the interface between the check and the conf deletion (the
// handler-level check-then-delete was the TOCTOU in #18: a row could be
// deleted while wg-quick state was live, orphans of conf under a running
// interface). Returns ErrServerActive when the interface is running; the
// caller must not touch the row afterward.
//
// Clients are deleted via the repository directly: the client service
// imports this package, so calling it here would be an import cycle.
func DeleteServerIfInactiveLocked(server domain.Server) error {
	if err := AssertServerOwnership(server); err != nil {
		return err
	}
	return WithServerLock(server.InterfaceName, func() error {
		// #37: re-read + assert inside the lock, and the DELETE itself is
		// owner-conditioned: an unconditional delete by id could remove a
		// row another instance claimed microseconds ago (it would keep a
		// live interface with no row).
		fresh, err := GetServerByID(int(server.ID))
		if err != nil {
			return err
		}
		if err := AssertServerOwnership(fresh); err != nil {
			return err
		}
		isActive, err := IsServerActive(fresh)
		if err != nil {
			return fmt.Errorf("failed to check server status: %w", err)
		}
		if isActive {
			return ErrServerActive
		}
		deleted, err := repository.DeleteServerIfOwned(server.ID, config.InstanceName())
		if err != nil {
			return fmt.Errorf("delete server: %w", err)
		}
		if !deleted {
			// row gone or owner changed under us
			return explainLostWrite(int(server.ID))
		}
		if err := repository.DeleteClientsByServerID(server.ID); err != nil {
			return fmt.Errorf("delete clients: %w", err)
		}
		return DeleteServerConf(fresh)
	})
}

// UpdateServerIfInactiveLocked applies the field update and removes the
// stale <iface>.conf as one critical section under the per-interface lock,
// so a deploy cannot slip between the inactive check and the conf removal
// and leave the freshly started interface with its config deleted under it
// (#18, same shape as DeleteServerIfInactiveLocked). Returns
// ErrServerActive when the interface is running.
func UpdateServerIfInactiveLocked(oldServer *domain.Server, newServer domain.Server) error {
	if err := AssertServerOwnership(*oldServer); err != nil {
		return err
	}
	return WithServerLock(oldServer.InterfaceName, func() error {
		// #37: re-read the row inside the lock and assert ownership on the
		// fresh copy. The handler's copy predates the lock, and across
		// instances the owner can change at any moment (reassign) — the
		// guard is only meaningful against the row as it is now.
		fresh, err := GetServerByID(int(oldServer.ID))
		if err != nil {
			return err
		}
		if err := AssertServerOwnership(fresh); err != nil {
			return err
		}
		isActive, err := IsServerActive(fresh)
		if err != nil {
			return fmt.Errorf("failed to check server status: %w", err)
		}
		if isActive {
			return ErrServerActive
		}
		if err := UpdateServerIfOwned(&fresh, newServer); err != nil {
			return err
		}
		return DeleteServerConf(fresh)
	})
}

func startServer(server domain.Server) error {
	serverConfigPath := config.GetEnv("WG_SERVER_CONF_PATH", "./")
	if string(serverConfigPath[len(serverConfigPath)-1]) != "/" {
		serverConfigPath = serverConfigPath + "/"
	}
	fullConfigPath := serverConfigPath + server.InterfaceName + constants.WgServerConfExt

	stderr, err := execWgQuick("up", fullConfigPath)
	if err != nil {
		return fmt.Errorf("failed to start server %s: %s", server.InterfaceName, scrubToolStderr(stderr))
	}

	log.Printf("Server started: %s", server.InterfaceName)
	return nil
}
