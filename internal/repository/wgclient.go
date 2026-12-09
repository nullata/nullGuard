// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package repository

import (
	"fmt"
	"log"
	"time"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/database"

	"gorm.io/gorm"
)

func FetchClientByIdAndServerId(reqClient domain.Client) (domain.Client, error) {
	var client domain.Client
	result := database.DB.Where("id = ? AND server_id = ?", reqClient.ID, reqClient.ServerID).First(&client)
	if result.Error != nil {
		log.Printf("Error finding client by id and server_id: %v", result.Error)
		return domain.Client{}, result.Error
	}
	return client, nil
}
func FetchServerClientsList(server domain.Server) ([]domain.Client, error) {
	var clientList []domain.Client
	// Order by id: conf rendering order must not depend on SQLite's scan
	// order (a future index could reorder rows), and the drift check
	// byte-compares the rendered conf against the on-disk file. syncconf
	// itself ignores peer order, so apply behavior is unaffected.
	result := database.DB.Where("server_id = ?", server.ID).Order("id").Find(&clientList)
	if result.Error != nil {
		log.Printf("Error fetching clients: %v", result.Error)
		return []domain.Client{}, result.Error
	}
	return clientList, nil
}

func FetchAllClientsCount() (int64, error) {
	var clientCount int64
	result := database.DB.Model(&domain.Client{}).Count(&clientCount)
	if result.Error != nil {
		log.Printf("Error counting clients: %v", result.Error)
		return 0, result.Error
	}
	return clientCount, nil
}

func CreateClient(client domain.Client) error {
	result := database.DB.Save(&client)
	if result.Error != nil {
		return result.Error
	}
	return nil
}

func FindConflictingClients(client domain.Client) ([]domain.Client, error) {
	var clientList []domain.Client
	result := database.DB.Where(
		"(name = ? AND server_id = ?) OR (address_cidr = ? AND server_id = ?)",
		client.Name, client.ServerID, client.AddressCidr, client.ServerID,
	).Find(&clientList)
	if result.Error != nil {
		log.Printf("Error fetching conflicting clients: %v", result.Error)
		return nil, result.Error
	}
	return clientList, nil
}

func DeleteClientByIDAndServerID(clientID uint, serverID uint) error {
	var client domain.Client
	result := database.DB.Where("id = ? AND server_id = ?", clientID, serverID).Delete(&client)
	if result.Error != nil {
		return fmt.Errorf("Error deleting client with ID %d and ServerID %d: %v", clientID, serverID, result.Error)
	}

	// check if client was actually deleted
	if result.RowsAffected == 0 {
		return fmt.Errorf("No client found with ID %d and ServerID %d", clientID, serverID)
	}

	return nil
}

func DeleteClientsByServerID(serverID uint) error {
	result := database.DB.Where("server_id = ?", serverID).Delete(&domain.Client{})
	if result.Error != nil {
		return fmt.Errorf("Error deleting clients for ServerID %d: %v", serverID, result.Error)
	}

	return nil
}

// SetClientDisabledAt soft-disables or re-enables a client with scoped
// single-column updates (same shape as RevokeApiToken): a stale full-row
// Save elsewhere can never resurrect or drop the flag, and a concurrent
// toggle cannot be clobbered by an update that loaded the row earlier.
// Passing nil clears DisabledAt (re-enable).
//
// The update is scoped to rows whose current state differs from the
// target (disabled_at IS NULL / IS NOT NULL): repeat disables keep the
// original "disabled since" timestamp, and no-op toggles touch nothing.
// Existence is checked separately because MySQL's RowsAffected counts
// CHANGED rows, not matched rows — reading 0 there must not be mistaken
// for not-found (SQLite/Postgres count matched rows, which is exactly
// the kind of divergence that hides this bug in tests).
func SetClientDisabledAt(clientID uint, serverID uint, disabledAt *time.Time) error {
	var exists int64
	if err := database.DB.Model(&domain.Client{}).
		Where("id = ? AND server_id = ?", clientID, serverID).
		Count(&exists).Error; err != nil {
		log.Printf("Error checking client for disable toggle: %v", err)
		return err
	}
	if exists == 0 {
		return gorm.ErrRecordNotFound // client not found or doesn't belong to server
	}

	q := database.DB.Model(&domain.Client{}).
		Where("id = ? AND server_id = ?", clientID, serverID)
	if disabledAt == nil {
		q = q.Where("disabled_at IS NOT NULL") // re-enable: only touch rows currently disabled
	} else {
		q = q.Where("disabled_at IS NULL") // disable: only touch rows currently enabled (a repeat disable keeps the original timestamp)
	}
	if err := q.Update("disabled_at", disabledAt).Error; err != nil {
		log.Printf("Error setting client disabled_at: %v", err)
		return err
	}

	return nil
}

// UpdateClient saves client field edits. disabled_at is deliberately
// omitted: the toggle path (SetClientDisabledAt) owns that column, and a
// full-row Save of a copy loaded before a concurrent toggle must never
// overwrite it (the #16 revoked-token class of bug).
func UpdateClient(client *domain.Client) error {
	// PSK columns are owned by SetClientPresharedKey: never write them
	// back from a row read earlier in the request.
	result := database.DB.Omit("DisabledAt", "PresharedKey", "PskChangedAt").Save(client)
	if result.Error != nil {
		return result.Error
	}
	return nil
}

// RotateClientKeys swaps a client's keypair and stamps key_rotated_at as
// one column-scoped UPDATE (never a whole-row Save, so concurrent edits of
// other fields survive). Returns gorm.ErrRecordNotFound when the client
// does not exist or does not belong to the server.
func RotateClientKeys(clientID uint, serverID uint, publicKey, privateKey string, rotatedAt time.Time) error {
	res := database.DB.Model(&domain.Client{}).
		Where("id = ? AND server_id = ?", clientID, serverID).
		Updates(map[string]interface{}{
			"public_key":     publicKey,
			"private_key":    privateKey,
			"key_rotated_at": rotatedAt,
		})
	if res.Error != nil {
		log.Printf("Error rotating client keys: %v", res.Error)
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound // client not found or doesn't belong to server
	}
	return nil
}

// SetClientPresharedKey writes (or clears, nil psk) the PSK column and
// stamps psk_changed_at as one column-scoped UPDATE — never a whole-row
// Save, so concurrent edits of other fields survive. Returns
// gorm.ErrRecordNotFound when the client does not exist or does not
// belong to the server. The PSK value never goes anywhere near a log
// line: only the column name is quoted in errors.
//
// It reports whether anything CHANGED, so the caller can tell "this
// client's PSK is off now" from "it was already off and nothing was
// written". That matters for the clear path: stamping psk_changed_at
// when there was no PSK to clear makes the UI cry "redistribute config"
// and the device to re-import for a change that never happened.
//
// The already-off test is part of the UPDATE (`preshared_key IS NOT
// NULL`), not a separate read: a check-then-write would race a
// concurrent generate and could stamp (or clear) on the strength of a
// value that had already moved on. When the UPDATE matches nothing we
// cannot tell "not found" from "already off" by RowsAffected alone —
// and a no-op update reports 0 affected rows even on a row that exists
// — so an existence check separates the two.
func SetClientPresharedKey(clientID uint, serverID uint, psk *string, changedAt time.Time) (bool, error) {
	q := database.DB.Model(&domain.Client{}).
		Where("id = ? AND server_id = ?", clientID, serverID)
	if psk == nil {
		// clearing: only touch a row that actually holds a key
		q = q.Where("preshared_key IS NOT NULL")
	}
	res := q.Updates(map[string]interface{}{
		"preshared_key":  psk,
		"psk_changed_at": changedAt,
	})
	if res.Error != nil {
		log.Printf("Error setting client preshared key: %v", res.Error)
		return false, res.Error
	}
	if res.RowsAffected > 0 {
		return true, nil
	}

	// nothing matched: either the client is unknown to this server, or
	// it already had no PSK. Ask the row directly.
	var count int64
	if err := database.DB.Model(&domain.Client{}).
		Where("id = ? AND server_id = ?", clientID, serverID).
		Count(&count).Error; err != nil {
		log.Printf("Error checking client for preshared key update: %v", err)
		return false, err
	}
	if count == 0 {
		return false, gorm.ErrRecordNotFound
	}
	return false, nil // already in the desired state
}
