// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package client

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"nullguard/internal/api/http/middleware"
	"nullguard/internal/api/http/models"
	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/config"
	database "nullguard/internal/infrastructure/database"
	"nullguard/internal/pkg/httputil"
	"nullguard/internal/pkg/validation"
	"nullguard/internal/repository"
	serverservice "nullguard/internal/service/server"
	utils "nullguard/internal/service/wireguard"
)

func BuildClientObj(name, publicKey, privateKey, address, allowedIps, dnsServers, exposedLans string, fullTunnel bool,
	id, keepalive, serverId *int) domain.Client {

	var exposedLansPtr *string
	if exposedLans != "" {
		exposedLansPtr = &exposedLans
	}

	client := domain.Client{
		Name:        name,
		PublicKey:   publicKey,
		PrivateKey:  privateKey,
		AddressCidr: address,
		AllowedIps:  allowedIps,
		DnsServers:  dnsServers,
		FullTunnel:  fullTunnel,
		ExposedLans: exposedLansPtr,
	}

	// assign server id if provided
	if serverId != nil {
		client.ServerID = uint(*serverId)
	}

	// assign keepalive; use 30 if nil
	if keepalive != nil {
		client.Keepalive = *keepalive
	} else {
		client.Keepalive = 30 // default value
	}

	// assign client id if provided
	if id != nil && *id > 0 {
		client.ID = uint(*id)
	}

	return client
}

func ConvertRawToClient(rawData models.RawClientData) (domain.Client, error) {
	idPtr, err := httputil.ConvertJsonNumToIntPtr(rawData.ID)
	if err != nil {
		return domain.Client{}, err
	}

	serverID, err := httputil.ConvertJsonNumToIntPtr(rawData.ServerID)
	if err != nil {
		return domain.Client{}, err
	}

	keepalive, err := httputil.ConvertJsonNumToIntPtr(rawData.Keepalive)
	if err != nil || keepalive == nil {
		defaultKeepalive := 30 // default value if not provided or invalid
		keepalive = &defaultKeepalive
	}

	mtu, err := httputil.ConvertJsonNumToIntPtr(rawData.Mtu)
	if err != nil {
		return domain.Client{}, fmt.Errorf("invalid MTU: %w", err)
	}

	client := BuildClientObj(rawData.Name, rawData.PublicKey, rawData.PrivateKey,
		rawData.AddressCidr, rawData.AllowedIps, rawData.DnsServers, rawData.ExposedLans, rawData.FullTunnel, idPtr, keepalive, serverID)
	client.Mtu = mtu
	return client, nil
}

// Client MTU bounds: 1280 is the IPv6 minimum (WireGuard refuses lower
// on a dual-stack interface); 9000 covers jumbo-frame LANs.
const (
	MinClientMtu = 1280
	MaxClientMtu = 9000
)

func Validate(client *domain.Client) error {
	client.Name = strings.TrimSpace(client.Name)
	client.AddressCidr = strings.TrimSpace(client.AddressCidr)
	client.PublicKey = strings.TrimSpace(client.PublicKey)
	client.PrivateKey = strings.TrimSpace(client.PrivateKey)

	if client.Name == "" {
		return fmt.Errorf("Client name cannot be empty")
	}

	if !validation.AllowedNameRegex.MatchString(client.Name) {
		return fmt.Errorf("Client name can only contain alphanumeric characters, dots (.), dashes (-), and underscores (_)")
	}

	server, err := serverservice.GetServerByID(int(client.ServerID))
	if err != nil {
		return err
	}

	if server.ID == 0 {
		return fmt.Errorf("Could not find an existing server with and id of %d", client.ServerID)
	}

	if client.PublicKey == "" {
		return fmt.Errorf("Client public key cannot be empty")
	}

	if client.PrivateKey == "" {
		return fmt.Errorf("Client private key cannot be empty")
	}

	if strings.Contains(client.PublicKey, " ") {
		return fmt.Errorf("Public key must not contain spaces")
	}

	if strings.Contains(client.PrivateKey, " ") {
		return fmt.Errorf("Private key must not contain spaces")
	}

	// newline injection into generated confs (#19); client Name is already
	// covered by AllowedNameRegex
	if err := validation.ValidateSingleLine("Public key", client.PublicKey); err != nil {
		return err
	}
	if err := validation.ValidateSingleLine("Private key", client.PrivateKey); err != nil {
		return err
	}

	if client.AddressCidr == "" {
		return fmt.Errorf("Client address CIDR cannot be empty")
	}

	clientIp, err := validation.ValidateCIDR(client.AddressCidr)
	if err != nil {
		return err
	}

	if client.Keepalive < 0 {
		return fmt.Errorf("Keepalive cannot be negative")
	}
	if client.Keepalive > 600 {
		return fmt.Errorf("Keepalive cannot exceed 600 seconds")
	}

	// validate conflicts only after the address is already validated
	conflictingClients, err := repository.FindConflictingClients(*client)
	if err != nil {
		return fmt.Errorf("Error validating unique client properties: %v", err)
	}

	for _, conflictingClient := range conflictingClients {
		if conflictingClient.ID != client.ID {
			if conflictingClient.Name == client.Name {
				return fmt.Errorf("A client with the specified name already exists for this server: %s", conflictingClient.Name)
			}
			if conflictingClient.AddressCidr == client.AddressCidr {
				return fmt.Errorf("A client with the specified address CIDR already exists: %s", conflictingClient.AddressCidr)
			}
		}
	}

	serverIp, err := validation.ValidateCIDR(server.Address)
	if err != nil {
		return err
	}

	if strings.TrimSpace(clientIp) == strings.TrimSpace(serverIp) {
		return fmt.Errorf("Client cannot have the same address as the server")
	}

	if strings.TrimSpace(client.AllowedIps) == "" {
		return fmt.Errorf("Server CIDR cannot be empty")
	}

	allowedIpsCIDRs := strings.Split(client.AllowedIps, ",")
	for i := range allowedIpsCIDRs {
		if _, err := validation.ValidateCIDR(strings.TrimSpace(allowedIpsCIDRs[i])); err != nil {
			return err
		}
	}

	client.DnsServers = strings.TrimSpace(client.DnsServers)
	if client.DnsServers != "" {
		dnsEntries := strings.Split(client.DnsServers, ",")
		if len(dnsEntries) > 2 {
			return fmt.Errorf("Maximum of 2 DNS servers allowed")
		}
		for i := range dnsEntries {
			if err := validation.ValidateIP(strings.TrimSpace(dnsEntries[i])); err != nil {
				return err
			}
		}
	}

	if client.Mtu != nil && (*client.Mtu < MinClientMtu || *client.Mtu > MaxClientMtu) {
		return fmt.Errorf("MTU must be between %d and %d, or empty", MinClientMtu, MaxClientMtu)
	}

	if client.ExposedLans != nil {
		for _, c := range validation.SplitCidrCsv(*client.ExposedLans) {
			if _, err := validation.ValidateCIDR(c); err != nil {
				return err
			}
		}
	}

	return nil
}

func BuildDefaultClient() (domain.Client, error) {
	defaultClientName := config.GetEnv("WG_CLIENT_DEFAULT_NAME", "")
	privateKey, publicKey, err := utils.GenerateWgKeys("client")
	if err != nil {
		return domain.Client{}, fmt.Errorf("failed to generate client keys: %w", err)
	}

	return domain.Client{
		Name:       defaultClientName,
		PublicKey:  publicKey,
		PrivateKey: privateKey,
	}, nil
}

func MapClientsToRawData(clients []domain.Client, peerStatuses map[string]serverservice.PeerStatus) []models.RawClientData {
	var rawClients []models.RawClientData

	for _, client := range clients {
		status := peerStatuses[client.PublicKey]
		disabledAt := ""
		if client.DisabledAt != nil {
			disabledAt = client.DisabledAt.UTC().Format(time.RFC3339)
		}
		keyRotatedAt := ""
		if client.KeyRotatedAt != nil {
			keyRotatedAt = client.KeyRotatedAt.UTC().Format(time.RFC3339)
		}
		pskChangedAt := ""
		if client.PskChangedAt != nil {
			pskChangedAt = client.PskChangedAt.UTC().Format(time.RFC3339)
		}
		rawClients = append(rawClients, models.RawClientData{
			ID:            json.Number(fmt.Sprintf("%d", client.ID)),
			Name:          client.Name,
			AddressCidr:   client.AddressCidr,
			AllowedIps:    client.AllowedIps,
			DnsServers:    client.DnsServers,
			Keepalive:     json.Number(fmt.Sprintf("%d", client.Keepalive)), // safe pointer dereference
			IsConnected:   status.IsConnected,
			LastHandshake: status.LastHandshake,
			TransferRx:    status.TransferRx,
			TransferTx:    status.TransferTx,
			Disabled:      client.IsDisabled(),
			DisabledAt:    disabledAt,
			KeyRotatedAt:  keyRotatedAt,

			// PSK state only — never the value (#44). The value lives in
			// the DB and is emitted into configs server-side.
			PresharedKeyEnabled: client.HasPresharedKey(),
			PskChangedAt:        pskChangedAt,
			Mtu:                 mtuNumber(client.Mtu),
		})
	}

	return rawClients
}

// assertClientServerOwnership blocks client mutations for servers owned by
// another instance (#37). Client rows live in the shared DB, but the live
// peer set lives in ONE host's kernel: a create/update/delete/disable that
// succeeds on a non-owner instance would report success while the owning
// host's interface keeps serving the old state — worst case a "disabled"
// client stays connected. Handlers map the sentinel to 409.
func assertClientServerOwnership(serverID uint) error {
	server, err := serverservice.GetServerByID(int(serverID))
	if err != nil {
		return fmt.Errorf("failed to fetch server: %w", err)
	}
	return serverservice.AssertServerOwnership(server)
}

func UpdateClient(oldClient *domain.Client, newClient domain.Client) error {
	if err := assertClientServerOwnership(newClient.ServerID); err != nil {
		return err
	}
	database.UpdateFieldIfChanged(&oldClient.Name, newClient.Name)
	database.UpdateFieldIfChanged(&oldClient.AddressCidr, newClient.AddressCidr)
	database.UpdateFieldIfChanged(&oldClient.AllowedIps, newClient.AllowedIps)
	database.UpdateFieldIfChanged(&oldClient.DnsServers, newClient.DnsServers)
	database.UpdateFieldIfChanged(&oldClient.FullTunnel, newClient.FullTunnel)
	database.UpdateFieldIfChanged(&oldClient.Keepalive, newClient.Keepalive)
	database.UpdatePointerFieldIfChanged(&oldClient.ExposedLans, newClient.ExposedLans)
	database.UpdatePointerFieldIfChanged(&oldClient.Mtu, newClient.Mtu)

	// save the updated object via repository
	return repository.UpdateClient(oldClient)
}

func ClearClientSessionData(w http.ResponseWriter, r *http.Request) {
	session, _ := middleware.Store.Get(r, "update-client") // err safe to ignore: gorilla returns a valid empty session on decode failure
	delete(session.Values, "clientData")
	delete(session.Values, "clientHasPsk")
	delete(session.Values, "serverInterface")
	delete(session.Values, "serverAddress")
	delete(session.Values, "serverSupernet")
	session.Save(r, w)
}

// GetClientByIDAndServerID retrieves a client by its ID and server ID
func GetClientByIDAndServerID(client domain.Client) (domain.Client, error) {
	return repository.FetchClientByIdAndServerId(client)
}

// GetServerClientsList retrieves all clients for a given server
func GetServerClientsList(server domain.Server) ([]domain.Client, error) {
	return repository.FetchServerClientsList(server)
}

// GetPeerExposedLans returns the deduped union of every client's ExposedLans on
// the given server, optionally excluding one client (pass 0 to include all).
// Use this to surface "reachable peer LANs" as a checkbox list on the client form.
func GetPeerExposedLans(server domain.Server, excludeClientID uint) ([]string, error) {
	clients, err := repository.FetchServerClientsList(server)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, c := range clients {
		if c.ID == excludeClientID || c.ExposedLans == nil {
			continue
		}
		for _, cidr := range validation.SplitCidrCsv(*c.ExposedLans) {
			if !seen[cidr] {
				seen[cidr] = true
				out = append(out, cidr)
			}
		}
	}
	return out, nil
}

// SetClientDisabled enables/disables a client (single-column update only
// — a concurrent full-row edit can never clobber the flag). Callers then
// push the change to a running interface with
// serverservice.ApplyClientChangesForced, mirroring how the
// create/update/delete handlers chain ApplyClientChanges after the DB
// write. Disabling is a revoke action, so the forced variant is used:
// "disabled" must not wait for the AutoRestart flag. The row, keys and IP
// allocation survive in both directions; only generated configs and
// downloads change. Re-enabling with a previously downloaded config works
// immediately by design (keys were never rotated) — use key rotation for
// a genuine compromise.
func SetClientDisabled(clientID uint, serverID uint, disabled bool) error {
	if err := assertClientServerOwnership(serverID); err != nil {
		return err
	}
	var disabledAt *time.Time
	if disabled {
		now := time.Now()
		disabledAt = &now
	}

	return repository.SetClientDisabledAt(clientID, serverID, disabledAt)
}

// generateClientKeys is the keypair seam for RotateClientKeys; tests
// replace it so they need no `wg` binary.
var generateClientKeys = utils.GenerateWgKeys

// RotateClientKeys replaces a client's keypair in place (#39): same row,
// ID, IP and settings, so nothing that refers to the client breaks. Only
// the three key columns are written (a concurrent edit of other fields is
// never clobbered). The old key is revoked by its public key leaving the
// generated server conf; callers push that to a running interface with
// serverservice.ApplyClientChangesForced, as the enable/disable toggle
// does, because rotation is a revoke action too. There is no config
// version to bump: configs and QR codes are rendered from the row on every
// request, so the next download already carries the new key. A disabled
// client stays disabled; it just gets new keys for when it comes back.
func RotateClientKeys(clientID uint, serverID uint) error {
	if err := assertClientServerOwnership(serverID); err != nil {
		return err
	}
	privateKey, publicKey, err := generateClientKeys("client")
	if err != nil {
		return fmt.Errorf("failed to generate client keys: %w", err)
	}
	privateKey, publicKey = strings.TrimSpace(privateKey), strings.TrimSpace(publicKey)
	if privateKey == "" || publicKey == "" {
		return fmt.Errorf("failed to generate client keys: empty key")
	}
	return repository.RotateClientKeys(clientID, serverID, publicKey, privateKey, time.Now())
}

// CreateClient creates a new client in the database
func CreateClient(client domain.Client) error {
	if err := assertClientServerOwnership(client.ServerID); err != nil {
		return err
	}
	return repository.CreateClient(client)
}

func DeleteClientByIDAndServerID(clientID uint, serverID uint) error {
	if err := assertClientServerOwnership(serverID); err != nil {
		return err
	}
	return repository.DeleteClientByIDAndServerID(clientID, serverID)
}

// DeleteClientsByServerID deletes all clients for a given server
func DeleteClientsByServerID(serverID uint) error {
	return repository.DeleteClientsByServerID(serverID)
}

// GetAllClientsCount retrieves the total count of all clients
func GetAllClientsCount() (int64, error) {
	return repository.FetchAllClientsCount()
}

// mtuNumber renders an optional MTU for the API; "" (omitted) when unset.
func mtuNumber(mtu *int) json.Number {
	if mtu == nil {
		return ""
	}
	return json.Number(fmt.Sprintf("%d", *mtu))
}
