// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package repository

import (
	"errors"
	"fmt"
	"log"

	"nullguard/internal/api/http/models"
	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/database"

	"gorm.io/gorm"
)

// ErrServerClaimed is returned by ClaimServerOwnership when the row is
// owned by a different instance (#37). Handlers map it to HTTP 409; the
// Owner carries the holding instance's name for the message.
type ErrServerClaimed struct {
	Owner string
}

func (e ErrServerClaimed) Error() string {
	return fmt.Sprintf("server is owned by instance %q", e.Owner)
}

func FetchServerByID(id int) (domain.Server, error) {
	var server domain.Server
	result := database.DB.Where("id = ?", id).First(&server)
	if result.Error != nil {
		log.Printf("Error fetching server: %v", result.Error)
		return domain.Server{}, result.Error
	}
	return server, nil
}

func FetchServerBaseList() ([]models.ServerBasic, error) {
	var serverList []models.ServerBasic
	result := database.DB.Model(&domain.Server{}).Select("id, interface_name, address, hosted_on").Find(&serverList)
	if result.Error != nil {
		log.Printf("Error fetching servers: %v", result.Error)
		return []models.ServerBasic{}, result.Error
	}
	return serverList, nil
}

func FetchServerList() ([]domain.Server, error) {
	var serverList []domain.Server
	result := database.DB.Find(&serverList)
	if result.Error != nil {
		log.Printf("Error fetching servers: %v", result.Error)
		return []domain.Server{}, result.Error
	}
	return serverList, nil
}

func FindServerByIdAndKeys(id int, publicKey, privateKey string) (domain.Server, error) {
	var server domain.Server
	result := database.DB.Where("id = ? AND public_key = ? AND private_key = ?", id, publicKey, privateKey).First(&server)

	if result.Error != nil {
		log.Printf("Error fetching server: %v", result.Error)
		return domain.Server{}, result.Error
	}
	return server, nil
}

func FindServerByIdAndInterfaceName(id int, interfaceName string) (domain.Server, error) {
	var server domain.Server
	result := database.DB.Where("id = ? AND interface_name = ?", id, interfaceName).First(&server)

	if result.Error != nil {
		log.Printf("Error fetching server: %v", result.Error)
		return domain.Server{}, result.Error
	}
	return server, nil
}

func CreateServer(server domain.Server) error {
	result := database.DB.Save(&server)
	if result.Error != nil {
		return result.Error
	}
	return nil
}

func FindConflictingServers(server domain.Server) ([]domain.Server, error) {
	var serverList []domain.Server
	result := database.DB.Where("address = ? OR interface_name = ? OR port = ?", server.Address, server.InterfaceName, server.Port).Find(&serverList)
	if result.Error != nil {
		log.Printf("Error fetching conflicting servers: %v", result.Error)
		return nil, result.Error
	}
	return serverList, nil
}

// UpdateServer updates the editable server columns from the given row.
// hosted_on is deliberately EXCLUDED (Omit): the whole-row copy the caller
// holds predates the lock and may predate a concurrent claim — Save() would
// write its stale HostedOn back (a NULL copy would un-claim a row another
// instance just claimed, or an old-owner copy would move ownership back).
// Ownership changes go exclusively through the claim/release/reassign
// primitives, which are conditional UPDATEs.
func UpdateServer(server *domain.Server) error {
	result := database.DB.Omit("hosted_on").Save(server)
	if result.Error != nil {
		return result.Error
	}
	return nil
}

// UpdateServerColumns writes the given column values for serverID, but only
// if the row is still owned by me (NULL or == me). #37 race hardening:
// callers act on a copy read before the lock; without the owner condition a
// reassign landing in between would be silently overwritten. Returns
// (updated bool, err): false means the row vanished or the owner changed
// since the caller read it — the service layer re-reads and decides.
//
// RowsAffected ambiguity (MySQL counts CHANGED rows) is resolved the same
// way as ClaimServerOwnership: on 0, re-read to distinguish no-op from
// foreign/no-row.
func UpdateServerColumns(serverID uint, me string, values map[string]interface{}) (bool, error) {
	delete(values, "hosted_on") // belt and braces: ownership never rides along
	res := database.DB.Model(&domain.Server{}).
		Where("id = ? AND (hosted_on IS NULL OR hosted_on = ?)", serverID, me).
		Updates(values)
	if res.Error != nil {
		return false, res.Error
	}
	if res.RowsAffected > 0 {
		return true, nil
	}
	var cur domain.Server
	if err := database.DB.Select("hosted_on").First(&cur, serverID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil // row gone
		}
		return false, err
	}
	if cur.HostedOn == nil || *cur.HostedOn == me {
		return true, nil // same-value no-op on a row we still own
	}
	return false, nil // foreign-owned: caller re-reads and refuses
}

// DeleteServerIfOwned unconditionally (hard) deletes the row only if it is
// currently owned by me (NULL or == me), and reports how many rows went.
// #37: an unconditional DELETE by id lets instance B delete a NULL row
// while instance A claims and starts it, leaving A running an interface
// with no row.
func DeleteServerIfOwned(serverID uint, me string) (bool, error) {
	res := database.DB.Unscoped().
		Where("id = ? AND (hosted_on IS NULL OR hosted_on = ?)", serverID, me).
		Delete(&domain.Server{})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

func DeleteServer(server *domain.Server) error {
	result := database.DB.Unscoped().Delete(server)
	if result.Error != nil {
		return result.Error
	}
	return nil
}

// ClaimServerOwnership atomically assigns hosted_on to instanceName if the
// row is unclaimed (NULL) or already owned by instanceName (#37). The
// conditional UPDATE is the cross-instance mutual exclusion for ownership:
// two instances racing to claim the same row can only both "succeed" if
// they present the same owner value; otherwise exactly one transition wins.
//
// Returns (claimedByMe bool, err error). RowsAffected == 0 with no error
// means another instance holds the claim (or the row is gone — see the
// existence check below, needed because MySQL counts CHANGED rows, not
// matched rows, mirroring the SetClientDisabledAt reasoning).
func ClaimServerOwnership(serverID uint, instanceName string) (bool, error) {
	var exists int64
	if err := database.DB.Model(&domain.Server{}).
		Where("id = ?", serverID).
		Count(&exists).Error; err != nil {
		log.Printf("Error checking server for ownership claim: %v", err)
		return false, err
	}
	if exists == 0 {
		return false, gorm.ErrRecordNotFound
	}

	res := database.DB.Model(&domain.Server{}).
		Where("id = ? AND (hosted_on IS NULL OR hosted_on = ?)", serverID, instanceName).
		Update("hosted_on", instanceName)
	if res.Error != nil {
		log.Printf("Error claiming server ownership: %v", res.Error)
		return false, res.Error
	}
	if res.RowsAffected > 0 {
		return true, nil
	}
	// RowsAffected == 0 is ambiguous and must be resolved by reading the
	// current owner: MySQL counts CHANGED rows, so a row already owned by
	// this instance matches the WHERE yet changes nothing (idempotent
	// re-claim), and a NULL-race can also land back on NULL (a release
	// between our UPDATE and the read). In the NULL case retry the
	// conditional UPDATE once instead of reporting success without owning
	// the row — otherwise the deploy would proceed on a row it does not
	// own while another instance could claim it concurrently.
	var cur domain.Server
	if err := database.DB.Select("hosted_on").First(&cur, serverID).Error; err != nil {
		return false, err
	}
	if cur.HostedOn != nil && *cur.HostedOn == instanceName {
		return true, nil // idempotent re-claim
	}
	if cur.HostedOn == nil {
		res2 := database.DB.Model(&domain.Server{}).
			Where("id = ? AND hosted_on IS NULL", serverID).
			Update("hosted_on", instanceName)
		if res2.Error != nil {
			return false, res2.Error
		}
		if res2.RowsAffected > 0 {
			return true, nil
		}
		// lost the retry race; fall through to report the winner
		if err := database.DB.Select("hosted_on").First(&cur, serverID).Error; err != nil {
			return false, err
		}
		if cur.HostedOn == nil || *cur.HostedOn == instanceName {
			return true, nil
		}
	}
	return false, ErrServerClaimed{Owner: *cur.HostedOn}
}

// ReleaseServerOwnership clears hosted_on (reassign-to-none /
// decommissioned-host path, #37). Scoped to rows currently held by
// fromInstance so releasing never steals a claim that moved since the
// caller read the row.
func ReleaseServerOwnership(serverID uint, fromInstance string) error {
	res := database.DB.Model(&domain.Server{}).
		Where("id = ? AND hosted_on = ?", serverID, fromInstance).
		Update("hosted_on", nil)
	if res.Error != nil {
		log.Printf("Error releasing server ownership: %v", res.Error)
		return res.Error
	}
	if res.RowsAffected == 0 {
		// idempotent release or the owner changed under us; the caller
		// re-checks state, not this count
		return nil
	}
	return nil
}

// ClaimServerOwnershipCAS moves hosted_on from exactly expectOwner to me
// (compare-and-set). Used by the startup force-adopt (#37): the caller only
// observed one owner value moments ago, and a reassign landing in between
// must not be silently overwritten. Returns adopted=false when the row is
// gone or its owner changed under us.
func ClaimServerOwnershipCAS(serverID uint, expectOwner, me string) (bool, error) {
	res := database.DB.Model(&domain.Server{}).
		Where("id = ? AND hosted_on = ?", serverID, expectOwner).
		Update("hosted_on", me)
	if res.Error != nil {
		return false, res.Error
	}
	if res.RowsAffected > 0 {
		return true, nil
	}
	// MySQL same-value no-op ambiguity: re-read. Still ours -> success;
	// anything else (changed owner, row gone) -> not adopted.
	var cur domain.Server
	if err := database.DB.Select("hosted_on").First(&cur, serverID).Error; err != nil {
		return false, err
	}
	return cur.HostedOn != nil && *cur.HostedOn == me, nil
}

// SetServerHostedOn forcibly (re)assigns hosted_on — the reassign endpoint's
// primitive (#37). It rewrites the column only and never touches wg; the
// service layer owns the "should this be allowed" decision.
func SetServerHostedOn(serverID uint, instanceName *string) error {
	// Existence checked up front rather than inferred from RowsAffected:
	// MySQL counts CHANGED rows, so assigning a value the row already has
	// would look like not-found.
	var exists int64
	if err := database.DB.Model(&domain.Server{}).
		Where("id = ?", serverID).
		Count(&exists).Error; err != nil {
		log.Printf("Error checking server for hosted_on set: %v", err)
		return err
	}
	if exists == 0 {
		return gorm.ErrRecordNotFound
	}

	if err := database.DB.Model(&domain.Server{}).
		Where("id = ?", serverID).
		Update("hosted_on", instanceName).Error; err != nil {
		log.Printf("Error setting server hosted_on: %v", err)
		return err
	}
	return nil
}
