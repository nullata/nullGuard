// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package repository

import (
	"errors"
	"testing"
	"time"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/database"
	"nullguard/internal/testutil"

	"gorm.io/gorm"
)

func seedRowClient(t *testing.T, srvID uint, name, addr string) domain.Client {
	t.Helper()
	c := domain.Client{
		ServerID:    srvID,
		Name:        name,
		PublicKey:   "pub-" + name,
		PrivateKey:  "priv-" + name,
		AddressCidr: addr,
		AllowedIps:  addr,
		Keepalive:   30,
	}
	if err := database.DB.Create(&c).Error; err != nil {
		t.Fatalf("seed client %s: %v", name, err)
	}
	return c
}

func TestSetClientDisabledAt(t *testing.T) {
	testutil.NewTestDB(t)
	c := seedRowClient(t, 1, "traveler", "10.0.0.5/32")

	t.Run("disable sets a timestamp, row survives", func(t *testing.T) {
		if err := SetClientDisabledAt(c.ID, 1, ptr(time.Now())); err != nil {
			t.Fatalf("disable: %v", err)
		}
		got, err := FetchClientByIdAndServerId(domain.Client{ID: c.ID, ServerID: 1})
		if err != nil {
			t.Fatalf("reload: %v", err)
		}
		if !got.IsDisabled() {
			t.Fatal("client should be disabled")
		}
		if got.PrivateKey != "priv-traveler" || got.AddressCidr != "10.0.0.5/32" {
			t.Fatalf("keys/IP must survive disable, got %+v", got)
		}
	})

	t.Run("re-enable clears the timestamp", func(t *testing.T) {
		if err := SetClientDisabledAt(c.ID, 1, nil); err != nil {
			t.Fatalf("re-enable: %v", err)
		}
		got, err := FetchClientByIdAndServerId(domain.Client{ID: c.ID, ServerID: 1})
		if err != nil {
			t.Fatalf("reload: %v", err)
		}
		if got.IsDisabled() {
			t.Fatal("client should be enabled again")
		}
	})

	t.Run("wrong server id is not found, never a silent success", func(t *testing.T) {
		if err := SetClientDisabledAt(c.ID, 999, ptr(time.Now())); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("want ErrRecordNotFound, got %v", err)
		}
	})

	// MySQL counts CHANGED rows (not matched) in RowsAffected, so a
	// no-op toggle used to look like not-found there. The scoped update
	// + explicit existence check must make no-op toggles succeed on all
	// three DBs — and a repeat disable must keep the ORIGINAL timestamp
	// so the UI's "disabled since" doesn't reset.
	t.Run("idempotent toggles keep the original timestamp", func(t *testing.T) {
		first := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		if err := SetClientDisabledAt(c.ID, 1, ptr(first)); err != nil {
			t.Fatalf("disable: %v", err)
		}
		// repeat disable: success, timestamp unchanged
		if err := SetClientDisabledAt(c.ID, 1, ptr(time.Now())); err != nil {
			t.Fatalf("repeat disable must succeed: %v", err)
		}
		got, err := FetchClientByIdAndServerId(domain.Client{ID: c.ID, ServerID: 1})
		if err != nil {
			t.Fatalf("reload: %v", err)
		}
		if got.DisabledAt == nil || !got.DisabledAt.Equal(first) {
			t.Fatalf("repeat disable must keep original timestamp, got %v", got.DisabledAt)
		}

		// enable, then enable again: both must succeed (second is a no-op)
		if err := SetClientDisabledAt(c.ID, 1, nil); err != nil {
			t.Fatalf("enable: %v", err)
		}
		if err := SetClientDisabledAt(c.ID, 1, nil); err != nil {
			t.Fatalf("re-enable of an enabled client must succeed: %v", err)
		}
		got, err = FetchClientByIdAndServerId(domain.Client{ID: c.ID, ServerID: 1})
		if err != nil {
			t.Fatalf("reload: %v", err)
		}
		if got.IsDisabled() {
			t.Fatal("client should be enabled")
		}
	})

	t.Run("disabled rows still show up in the server list (allocation survives)", func(t *testing.T) {
		if err := SetClientDisabledAt(c.ID, 1, ptr(time.Now())); err != nil {
			t.Fatalf("disable: %v", err)
		}
		list, err := FetchServerClientsList(domain.Server{ID: 1})
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(list) != 1 {
			t.Fatalf("disabled client must still be listed, got %d", len(list))
		}
	})
}

// Regression guard (#16 class, client edition): UpdateClient does a
// full-row Save of a struct possibly loaded before a concurrent toggle.
// disabled_at must be omitted from that Save so an edit can never
// resurrect a disabled client or drop a fresh disable.
func TestUpdateClient_DoesNotTouchDisabledAt(t *testing.T) {
	testutil.NewTestDB(t)
	c := seedRowClient(t, 1, "stale-edit", "10.0.0.6/32")

	// load the row BEFORE the toggle (the stale-copy scenario)
	stale, err := FetchClientByIdAndServerId(domain.Client{ID: c.ID, ServerID: 1})
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	// toggle lands first
	if err := SetClientDisabledAt(c.ID, 1, ptr(time.Now())); err != nil {
		t.Fatalf("disable: %v", err)
	}

	// then a field edit from the stale copy saves
	stale.Keepalive = 45
	if err := UpdateClient(&stale); err != nil {
		t.Fatalf("update: %v", err)
	}

	got, err := FetchClientByIdAndServerId(domain.Client{ID: c.ID, ServerID: 1})
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !got.IsDisabled() {
		t.Fatal("stale full-row Save revived a disabled client")
	}
	if got.Keepalive != 45 {
		t.Fatalf("field edit should still apply, got keepalive %d", got.Keepalive)
	}

	// and the reverse: an edit cannot silently disable either
	enabled, err := FetchClientByIdAndServerId(domain.Client{ID: c.ID, ServerID: 1})
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if err := SetClientDisabledAt(c.ID, 1, nil); err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	enabled.Name = "renamed"
	if err := UpdateClient(&enabled); err != nil {
		t.Fatalf("update: %v", err)
	}
	got2, err := FetchClientByIdAndServerId(domain.Client{ID: c.ID, ServerID: 1})
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got2.IsDisabled() {
		t.Fatal("full-row Save must not set disabled_at either")
	}
}

func ptr[T any](v T) *T { return &v }
