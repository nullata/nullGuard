// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package client

import (
	"fmt"
	"time"

	"nullguard/internal/repository"
	utils "nullguard/internal/service/wireguard"
)

// Per-client preshared key (PSK, #44): an opt-in, per-peer shared
// secret (32 bytes, base64 — byte-identical to `wg genpsk`) mixed into
// every handshake (Noise IKpsk2). The same value is emitted in the
// server's [Peer] block and in this client's own .conf/QR.
//
// The API is a tri-state action ("off" | "generate"); the value is ALWAYS
// generated server-side. A user-supplied PSK is never accepted: a value
// containing a newline could inject [Peer]/PostUp lines into the server
// conf, and wg-quick executes PostUp as root.

// PskAction is the tri-state toggle of SetClientPresharedKey.
type PskAction string

const (
	// PskActionOff clears the PSK (the DB goes back to NULL = off).
	PskActionOff PskAction = "off"
	// PskActionGenerate generates a new PSK — on an existing PSK this is
	// the regenerate action.
	PskActionGenerate PskAction = "generate"
)

// generateClientPsk is the PSK seam for SetClientPresharedKey; tests
// replace it so they need no crypto/rand (the real generator is pure Go).
var generateClientPsk = utils.GeneratePresharedKey

// SetClientPresharedKey enables, regenerates, or clears a client's PSK in
// place: only the two PSK columns are written (a concurrent edit of other
// fields is never clobbered), and psk_changed_at is stamped on every
// transition so the UI can flag "redistribute config".
//
// Like key rotation, this is a revoke action on the already-distributed
// config: the client's handshake fails (silently — the device just keeps
// retrying) until it re-imports its new config. Existing sessions keep
// passing traffic for ~2–3 minutes (until the next rekey), so the change
// does not read as "broken" immediately. Callers push it live with
// serverservice.ApplyClientChangesForced, exactly like rotateclientkeys.
// It returns whether the row actually changed. Clearing a PSK on a
// client that had none is a no-op (nothing is stamped, nothing breaks
// on the device), and the caller uses that to avoid telling the
// operator to redistribute a config that did not change.
func SetClientPresharedKey(clientID uint, serverID uint, action PskAction) (bool, error) {
	if err := assertClientServerOwnership(serverID); err != nil {
		return false, err
	}

	switch action {
	case PskActionOff:
		return repository.SetClientPresharedKey(clientID, serverID, nil, time.Now())
	case PskActionGenerate:
		psk, err := generateClientPsk()
		if err != nil {
			return false, fmt.Errorf("failed to generate preshared key: %w", err)
		}
		return repository.SetClientPresharedKey(clientID, serverID, &psk, time.Now())
	default:
		return false, fmt.Errorf("unknown preshared key action: %q", action)
	}
}
