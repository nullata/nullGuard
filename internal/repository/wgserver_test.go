// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package repository

import (
	"errors"
	"testing"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/database"
	"nullguard/internal/testutil"

	"gorm.io/gorm"
)

func ptrStr(s string) *string { return &s }

func seedRowServer(t *testing.T, iface, addr string, port int) domain.Server {
	t.Helper()
	s := domain.Server{
		InterfaceName: iface,
		Address:       addr,
		Port:          port,
		PublicKey:     "pub-" + iface,
		PrivateKey:    "priv-" + iface,
		WANAddress:    "203.0.113.1",
	}
	if err := database.DB.Create(&s).Error; err != nil {
		t.Fatalf("seed server %s: %v", iface, err)
	}
	return s
}

func reloadHostedOn(t *testing.T, id uint) *string {
	t.Helper()
	var s domain.Server
	if err := database.DB.Select("hosted_on").First(&s, id).Error; err != nil {
		t.Fatalf("reload server: %v", err)
	}
	return s.HostedOn
}

func TestClaimServerOwnership(t *testing.T) {
	testutil.NewTestDB(t)
	s := seedRowServer(t, "wg0", "10.0.0.1/24", 51820)

	t.Run("first claim wins an unassigned row", func(t *testing.T) {
		ok, err := ClaimServerOwnership(s.ID, "host-a")
		if err != nil || !ok {
			t.Fatalf("claim: ok=%v err=%v", ok, err)
		}
		if got := reloadHostedOn(t, s.ID); got == nil || *got != "host-a" {
			t.Fatalf("hosted_on = %v, want host-a", got)
		}
	})

	t.Run("second instance cannot steal", func(t *testing.T) {
		ok, err := ClaimServerOwnership(s.ID, "host-b")
		if ok {
			t.Fatal("host-b must not claim a row owned by host-a")
		}
		var claimed ErrServerClaimed
		if !errors.As(err, &claimed) {
			t.Fatalf("want ErrServerClaimed, got %v", err)
		}
		if claimed.Owner != "host-a" {
			t.Fatalf("owner = %q, want host-a", claimed.Owner)
		}
		if got := reloadHostedOn(t, s.ID); got == nil || *got != "host-a" {
			t.Fatalf("owner must not change, got %v", got)
		}
	})

	t.Run("re-claim by the owner is idempotent", func(t *testing.T) {
		ok, err := ClaimServerOwnership(s.ID, "host-a")
		if err != nil || !ok {
			t.Fatalf("re-claim: ok=%v err=%v", ok, err)
		}
	})

	t.Run("claim after release succeeds", func(t *testing.T) {
		if err := ReleaseServerOwnership(s.ID, "host-a"); err != nil {
			t.Fatalf("release: %v", err)
		}
		if got := reloadHostedOn(t, s.ID); got != nil {
			t.Fatalf("hosted_on = %v, want NULL", got)
		}
		ok, err := ClaimServerOwnership(s.ID, "host-b")
		if err != nil || !ok {
			t.Fatalf("claim after release: ok=%v err=%v", ok, err)
		}
		if got := reloadHostedOn(t, s.ID); got == nil || *got != "host-b" {
			t.Fatalf("hosted_on = %v, want host-b", got)
		}
	})

	t.Run("missing row is not-found", func(t *testing.T) {
		ok, err := ClaimServerOwnership(999999, "host-a")
		if ok {
			t.Fatal("claim of missing row must not report success")
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("want ErrRecordNotFound, got %v", err)
		}
	})
}

func TestReleaseServerOwnership(t *testing.T) {
	testutil.NewTestDB(t)

	t.Run("release only clears the named holder's claim", func(t *testing.T) {
		s := seedRowServer(t, "wg1", "10.1.0.1/24", 51821)
		if _, err := ClaimServerOwnership(s.ID, "host-a"); err != nil {
			t.Fatalf("claim: %v", err)
		}
		// a stale release from a different instance must not steal
		if err := ReleaseServerOwnership(s.ID, "host-b"); err != nil {
			t.Fatalf("foreign release: %v", err)
		}
		if got := reloadHostedOn(t, s.ID); got == nil || *got != "host-a" {
			t.Fatalf("foreign release must not clear, got %v", got)
		}
		if err := ReleaseServerOwnership(s.ID, "host-a"); err != nil {
			t.Fatalf("own release: %v", err)
		}
		if got := reloadHostedOn(t, s.ID); got != nil {
			t.Fatalf("hosted_on = %v, want NULL", got)
		}
	})

	t.Run("release on unclaimed row is a no-op", func(t *testing.T) {
		s := seedRowServer(t, "wg2", "10.2.0.1/24", 51822)
		if err := ReleaseServerOwnership(s.ID, "host-x"); err != nil {
			t.Fatalf("release unclaimed: %v", err)
		}
		if got := reloadHostedOn(t, s.ID); got != nil {
			t.Fatalf("hosted_on = %v, want NULL", got)
		}
	})
}

func TestSetServerHostedOn(t *testing.T) {
	testutil.NewTestDB(t)
	s := seedRowServer(t, "wg3", "10.3.0.1/24", 51823)

	t.Run("force-assign to another instance (reassign path)", func(t *testing.T) {
		if _, err := ClaimServerOwnership(s.ID, "host-a"); err != nil {
			t.Fatalf("claim: %v", err)
		}
		if err := SetServerHostedOn(s.ID, ptrStr("host-b")); err != nil {
			t.Fatalf("force-assign: %v", err)
		}
		if got := reloadHostedOn(t, s.ID); got == nil || *got != "host-b" {
			t.Fatalf("hosted_on = %v, want host-b", got)
		}
	})

	t.Run("force-release to NULL", func(t *testing.T) {
		if err := SetServerHostedOn(s.ID, nil); err != nil {
			t.Fatalf("force-release: %v", err)
		}
		if got := reloadHostedOn(t, s.ID); got != nil {
			t.Fatalf("hosted_on = %v, want NULL", got)
		}
	})

	t.Run("missing row is not-found", func(t *testing.T) {
		if err := SetServerHostedOn(999999, ptrStr("host-a")); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("want ErrRecordNotFound, got %v", err)
		}
	})
}

func TestUpdateServerColumns(t *testing.T) {
	testutil.NewTestDB(t)
	s := seedRowServer(t, "wg10", "10.10.0.1/24", 51830)

	t.Run("hosted_on never written from the values map", func(t *testing.T) {
		if _, err := ClaimServerOwnership(s.ID, "host-a"); err != nil {
			t.Fatalf("claim: %v", err)
		}
		// the #37 clobber class: a caller holding a stale NULL copy tries
		// to ride hosted_on along in an update
		vals := map[string]interface{}{"comment": "edited", "hosted_on": nil}
		ok, err := UpdateServerColumns(s.ID, "host-a", vals)
		if err != nil || !ok {
			t.Fatalf("update: ok=%v err=%v", ok, err)
		}
		if got := reloadHostedOn(t, s.ID); got == nil || *got != "host-a" {
			t.Fatalf("hosted_on = %v, must stay host-a", got)
		}
	})

	t.Run("foreign-owned row is not updated", func(t *testing.T) {
		if err := SetServerHostedOn(s.ID, ptrStr("host-b")); err != nil {
			t.Fatalf("reassign: %v", err)
		}
		ok, err := UpdateServerColumns(s.ID, "host-a", map[string]interface{}{"comment": "stolen"})
		if err != nil {
			t.Fatalf("err: %v", err)
		}
		if ok {
			t.Fatal("host-a must not update a host-b row")
		}
		var cur domain.Server
		if err := database.DB.First(&cur, s.ID).Error; err != nil {
			t.Fatal(err)
		}
		if cur.Comment != "edited" {
			t.Fatalf("comment changed to %q on a foreign row", cur.Comment)
		}
	})

	t.Run("same-value no-op on an owned row still reports success", func(t *testing.T) {
		// MySQL counts CHANGED rows; the re-read must resolve 0 to success
		ok, err := UpdateServerColumns(s.ID, "host-b", map[string]interface{}{"comment": "edited"})
		if err != nil || !ok {
			t.Fatalf("want success, got ok=%v err=%v", ok, err)
		}
	})
}

func TestDeleteServerIfOwned(t *testing.T) {
	testutil.NewTestDB(t)
	s := seedRowServer(t, "wg11", "10.11.0.1/24", 51831)

	t.Run("foreign instance cannot delete", func(t *testing.T) {
		if _, err := ClaimServerOwnership(s.ID, "host-a"); err != nil {
			t.Fatalf("claim: %v", err)
		}
		del, err := DeleteServerIfOwned(s.ID, "host-b")
		if err != nil {
			t.Fatalf("err: %v", err)
		}
		if del {
			t.Fatal("host-b deleted a host-a row")
		}
	})

	t.Run("owner deletes; unowned deletable", func(t *testing.T) {
		del, err := DeleteServerIfOwned(s.ID, "host-a")
		if err != nil || !del {
			t.Fatalf("want deleted, got del=%v err=%v", del, err)
		}
		u := seedRowServer(t, "wg12", "10.12.0.1/24", 51832)
		del, err = DeleteServerIfOwned(u.ID, "host-a")
		if err != nil || !del {
			t.Fatalf("unclaimed row must be deletable by me: del=%v err=%v", del, err)
		}
	})
}

func TestClaimServerOwnershipCAS(t *testing.T) {
	testutil.NewTestDB(t)
	s := seedRowServer(t, "wg13", "10.13.0.1/24", 51833)

	t.Run("CAS fails when owner moved", func(t *testing.T) {
		if err := SetServerHostedOn(s.ID, ptrStr("host-a")); err != nil {
			t.Fatal(err)
		}
		ok, err := ClaimServerOwnershipCAS(s.ID, "stale-owner", "host-b")
		if err != nil {
			t.Fatalf("err: %v", err)
		}
		if ok {
			t.Fatal("CAS must not adopt when observed owner is stale")
		}
		if got := reloadHostedOn(t, s.ID); got == nil || *got != "host-a" {
			t.Fatalf("hosted_on = %v, must stay host-a", got)
		}
	})

	t.Run("CAS succeeds on the observed owner", func(t *testing.T) {
		ok, err := ClaimServerOwnershipCAS(s.ID, "host-a", "host-b")
		if err != nil || !ok {
			t.Fatalf("want adopted, got ok=%v err=%v", ok, err)
		}
		if got := reloadHostedOn(t, s.ID); got == nil || *got != "host-b" {
			t.Fatalf("hosted_on = %v, want host-b", got)
		}
	})
}
