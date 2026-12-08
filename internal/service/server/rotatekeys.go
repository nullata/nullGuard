// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package server

import (
	"fmt"
	"strings"
	"time"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/config"
	"nullguard/internal/repository"
	utils "nullguard/internal/service/wireguard"
)

// generateServerKeys is the keypair seam for RotateServerKeysLocked; tests
// replace it so they need no `wg` binary.
var generateServerKeys = utils.GenerateWgKeys

// ServerKeyRotation reports what a server key rotation did.
type ServerKeyRotation struct {
	// Restarted is true when the interface was running and was bounced
	// with the new key. False means it was stopped: the on-disk conf was
	// rewritten and the key takes effect at the next start.
	Restarted bool
	// Clients is how many clients need a new config (every client of the
	// server, disabled ones included: their configs carry the server's
	// public key too).
	Clients int
}

// ErrServerKeysRotatedApplyFailed wraps a failure that happened AFTER the
// new keypair was committed to the DB: the rotation stands, but the
// running interface could not be restarted with it.
type ErrServerKeysRotatedApplyFailed struct{ Err error }

func (e *ErrServerKeysRotatedApplyFailed) Error() string {
	return "server keys rotated, but restarting the interface failed: " + e.Err.Error()
}

func (e *ErrServerKeysRotatedApplyFailed) Unwrap() error { return e.Err }

// RotateServerKeysLocked replaces a server's keypair (#39). Unlike a client
// rotation this invalidates EVERY client of the server at once: their
// configs pin the server's public key, so all of them need a new config.
// It is therefore a separate, explicit action, never bundled with client
// rotation.
//
// Everything runs under the per-interface lock: the row is re-read and
// ownership re-asserted inside it (#37), the key columns are written with
// an owner-conditioned, column-scoped UPDATE, and then a running interface
// is restarted (stop, regenerate conf, start: syncconf could set the key
// live too, but every handshake breaks either way and the restart also
// keeps the on-disk conf in step). A stopped interface just gets its
// on-disk conf rewritten, so an out-of-band `wg-quick up` cannot load the
// old key.
func RotateServerKeysLocked(server domain.Server) (ServerKeyRotation, error) {
	var out ServerKeyRotation
	if err := AssertServerOwnership(server); err != nil {
		return out, err
	}

	// Key generation shells out to wg; do it before taking the lock, and
	// before writing anything, so a failure leaves the row untouched.
	privateKey, publicKey, err := generateServerKeys("server")
	if err != nil {
		return out, fmt.Errorf("failed to generate server keys: %w", err)
	}
	privateKey, publicKey = strings.TrimSpace(privateKey), strings.TrimSpace(publicKey)
	if privateKey == "" || publicKey == "" {
		return out, fmt.Errorf("failed to generate server keys: empty key")
	}

	err = WithServerLock(server.InterfaceName, func() error {
		fresh, err := GetServerByID(int(server.ID))
		if err != nil {
			return err
		}
		if err := AssertServerOwnership(fresh); err != nil {
			return err
		}
		if fresh.InterfaceName != server.InterfaceName {
			return fmt.Errorf("server %d was renamed from %s to %s; reload and try again",
				server.ID, server.InterfaceName, fresh.InterfaceName)
		}

		clients, err := repository.FetchServerClientsList(fresh)
		if err != nil {
			return fmt.Errorf("failed to fetch clients for server %s: %w", fresh.InterfaceName, err)
		}
		out.Clients = len(clients)

		isActive, err := IsServerActive(fresh)
		if err != nil {
			return fmt.Errorf("failed to check server status: %w", err)
		}

		now := time.Now()
		ok, err := repository.UpdateServerColumns(fresh.ID, config.InstanceName(), map[string]interface{}{
			"public_key":     publicKey,
			"private_key":    privateKey,
			"key_rotated_at": now,
		})
		if err != nil {
			return err
		}
		if !ok {
			return explainLostWrite(int(fresh.ID))
		}
		fresh.PublicKey, fresh.PrivateKey, fresh.KeyRotatedAt = publicKey, privateKey, &now

		if !isActive {
			if err := GenerateServerConfig(fresh); err != nil {
				return &ErrServerKeysRotatedApplyFailed{Err: fmt.Errorf("rewrite conf: %w", err)}
			}
			return nil
		}
		if err := restartServer(fresh); err != nil {
			return &ErrServerKeysRotatedApplyFailed{Err: err}
		}
		out.Restarted = true
		return nil
	})
	return out, err
}
