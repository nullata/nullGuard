// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package server

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/config"
	"nullguard/internal/infrastructure/database"
	"nullguard/internal/repository"
	"nullguard/internal/testutil"
)

// Service-layer enforcement for #37: with an instance identity set, every
// lifecycle mutation on a foreign-owned server must refuse with
// ErrServerOwnedByOtherInstance BEFORE touching wg or the row, and the
// deploy path must claim unclaimed rows atomically.

// identity pins this process's instance name for a test (INSTANCE_NAME
// overrides the hostname fallback; empty/unset leaves it alone, so on CI
// hosts the name is whatever os.Hostname gives and ownership stays active).
func identity(t *testing.T, name string) {
	t.Helper()
	t.Setenv("INSTANCE_NAME", name)
	config.ForgetInstanceNameForTesting()
	t.Cleanup(config.ForgetInstanceNameForTesting)
}

func owned(s string) *string { return &s }

// fakeWg installs wg-quick/wg-show stubs that mirror a live interface
// named `active` ("" = none), counting every wg-quick invocation.
type fakeWg struct {
	active   atomic.Value // string
	privKeys atomic.Value // map[string]string: iface -> private-key output
	upCalls  atomic.Int32
	confPath string
}

func (f *fakeWg) install(t *testing.T) {
	t.Helper()
	realQuick, realShow, realPriv := execWgQuick, execWgShowInterfaces, execWgShowPrivateKey
	execWgQuick = func(args ...string) (string, error) {
		if args[0] == "up" {
			f.upCalls.Add(1)
			f.active.Store(ifaceOf(args[1]))
		}
		return "", nil
	}
	execWgShowInterfaces = func() (string, error) { return f.active.Load().(string), nil }
	// private-key stub: the key stored per interface name ("" = no output)
	execWgShowPrivateKey = func(iface string) (string, error) {
		if v := f.privKeys.Load(); v != nil {
			if m, ok := v.(map[string]string); ok {
				return m[iface], nil
			}
		}
		return "", nil
	}
	t.Cleanup(func() {
		execWgQuick, execWgShowInterfaces, execWgShowPrivateKey = realQuick, realShow, realPriv
	})
}

func seedOwned(t *testing.T, iface string, owner *string) domain.Server {
	t.Helper()
	s := testServer(iface)
	s.Address = "10.241." + strings.TrimPrefix(iface, "wg") + ".1/24"
	s.Port = 51900 + atoiSafe(strings.TrimPrefix(iface, "wg"))
	s.HostedOn = owner
	createServerRow(t, &s)
	return s
}

func atoiSafe(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}

func reloadRow(t *testing.T, id uint) domain.Server {
	t.Helper()
	var s domain.Server
	if err := database.DB.First(&s, id).Error; err != nil {
		t.Fatalf("reload server: %v", err)
	}
	return s
}

func TestDeployServerLocked_ClaimAndOwnership(t *testing.T) {
	testutil.NewTestDB(t)
	identity(t, "host-a")

	t.Run("deploy on foreign-owned row refuses before any wg call", func(t *testing.T) {
		f := &fakeWg{}
		f.active.Store("")
		f.install(t)

		srv := seedOwned(t, "wg1", owned("host-b"))
		err := DeployServerLocked(srv)
		if !errors.Is(err, ErrServerOwnedByOtherInstance) {
			t.Fatalf("want ErrServerOwnedByOtherInstance, got %v", err)
		}
		if !strings.Contains(err.Error(), "host-b") {
			t.Fatalf("error should name the owner, got %v", err)
		}
		if got := f.upCalls.Load(); got != 0 {
			t.Fatalf("wg-quick must not run, %d calls", got)
		}
		if got := reloadRow(t, srv.ID).HostedOn; got == nil || *got != "host-b" {
			t.Fatalf("owner must not change, got %v", got)
		}
	})

	t.Run("deploy claims an unclaimed row and starts the interface", func(t *testing.T) {
		t.Setenv("WG_SERVER_CONF_PATH", t.TempDir())
		f := &fakeWg{}
		f.active.Store("")
		f.install(t)

		srv := seedOwned(t, "wg2", nil)
		if err := DeployServerLocked(srv); err != nil {
			t.Fatalf("deploy: %v", err)
		}
		if got := f.upCalls.Load(); got != 1 {
			t.Fatalf("want 1 wg-quick up, got %d", got)
		}
		got := reloadRow(t, srv.ID).HostedOn
		if got == nil || *got != "host-a" {
			t.Fatalf("hosted_on = %v, want host-a", got)
		}
	})

	t.Run("deploy on own row re-claims and proceeds", func(t *testing.T) {
		t.Setenv("WG_SERVER_CONF_PATH", t.TempDir())
		f := &fakeWg{}
		f.active.Store("")
		f.install(t)

		srv := seedOwned(t, "wg3", owned("host-a"))
		if err := DeployServerLocked(srv); err != nil {
			t.Fatalf("deploy: %v", err)
		}
		if got := f.upCalls.Load(); got != 1 {
			t.Fatalf("want 1 wg-quick up, got %d", got)
		}
	})
}

func TestLifecycleGuards_ForeignOwned(t *testing.T) {
	testutil.NewTestDB(t)
	identity(t, "host-a")

	f := &fakeWg{}
	f.active.Store("wg4") // the interface is live (on the owner's host, as far as wg here sees it)
	f.install(t)

	srv := seedOwned(t, "wg4", owned("host-b"))

	if err := StopServerLocked(srv); !errors.Is(err, ErrServerOwnedByOtherInstance) {
		t.Fatalf("stop: want ownership error, got %v", err)
	}
	if err := RestartServerLocked(srv); !errors.Is(err, ErrServerOwnedByOtherInstance) {
		t.Fatalf("restart: want ownership error, got %v", err)
	}
	if err := DeleteServerIfInactiveLocked(srv); !errors.Is(err, ErrServerOwnedByOtherInstance) {
		t.Fatalf("delete: want ownership error, got %v", err)
	}
	if err := SetAutoRestart(int(srv.ID), true); !errors.Is(err, ErrServerOwnedByOtherInstance) {
		t.Fatalf("auto-restart: want ownership error, got %v", err)
	}

	// row untouched: still owned, still active-flagged, flag not flipped
	got := reloadRow(t, srv.ID)
	if got.HostedOn == nil || *got.HostedOn != "host-b" {
		t.Fatalf("owner changed: %v", got.HostedOn)
	}
	if got.AutoRestart {
		t.Fatal("AutoRestart must not be set by a foreign instance")
	}
}

func TestApplyClientChanges_ForeignOwnedRefused(t *testing.T) {
	testutil.NewTestDB(t)
	identity(t, "host-a")

	f := &fakeWg{}
	f.active.Store("wg5")
	f.install(t)

	srv := seedOwned(t, "wg5", owned("host-b"))
	if err := database.DB.Create(&domain.Client{
		Name: "c", PublicKey: "cpub", PrivateKey: "cpriv",
		AddressCidr: "10.241.5.9/32", AllowedIps: "10.241.5.0/24", ServerID: srv.ID,
	}).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}

	_, err := ApplyClientChanges(int(srv.ID))
	if !errors.Is(err, ErrServerOwnedByOtherInstance) {
		t.Fatalf("apply: want ownership error, got %v", err)
	}
	_, err = ApplyClientChangesForced(int(srv.ID))
	if !errors.Is(err, ErrServerOwnedByOtherInstance) {
		t.Fatalf("forced apply: want ownership error, got %v", err)
	}
}

func TestAutoStartServers_ForeignOwnedSkipped(t *testing.T) {
	testutil.NewTestDB(t)
	identity(t, "host-a")
	t.Setenv("AUTO_START_SERVERS", "true")
	t.Setenv("WG_SERVER_CONF_PATH", t.TempDir())

	f := &fakeWg{}
	f.active.Store("")
	f.install(t)

	seedOwned(t, "wg6", owned("host-b")) // foreign: must not auto-start
	seedOwned(t, "wg7", nil)             // unclaimed: claimed + started (reboot-after-upgrade path)
	own := seedOwned(t, "wg8", owned("host-a"))

	AutoStartServers()

	// The owned row and the unclaimed row start (the unclaimed one is
	// claimed on the way); the foreign-owned row does not.
	if got := f.upCalls.Load(); got != 2 {
		t.Fatalf("want 2 wg-quick up (claimed + owned), got %d", got)
	}
	if got := reloadRow(t, own.ID).HostedOn; got == nil || *got != "host-a" {
		t.Fatalf("owned row hosted_on = %v, want host-a", got)
	}
	var wg7 domain.Server
	if err := database.DB.Where("interface_name = ?", "wg7").First(&wg7).Error; err != nil {
		t.Fatal(err)
	}
	if wg7.HostedOn == nil || *wg7.HostedOn != "host-a" {
		t.Fatalf("unclaimed row after auto-start: %v, want host-a", wg7.HostedOn)
	}
	var wg6 domain.Server
	if err := database.DB.Where("interface_name = ?", "wg6").First(&wg6).Error; err != nil {
		t.Fatal(err)
	}
	if wg6.HostedOn == nil || *wg6.HostedOn != "host-b" {
		t.Fatalf("foreign row must stay host-b, got %v", wg6.HostedOn)
	}
}

// #37 review findings: owner moving under a queued mutation, and
// force-adopt requiring positive keypair proof.

func TestUpdateAndToggle_OwnerMovedUnderUs(t *testing.T) {
	testutil.NewTestDB(t)
	identity(t, "host-a")

	s := seedOwned(t, "wg20", nil) // copied while unclaimed...

	// simulate the race: the row gets claimed by another instance after
	// our copy was taken
	if err := repository.SetServerHostedOn(s.ID, owned("host-b")); err != nil {
		t.Fatal(err)
	}

	stale := s // the pre-lock copy
	if err := UpdateServerIfOwned(&stale, stale); !errors.Is(err, ErrServerOwnedByOtherInstance) {
		t.Fatalf("update with stale copy: want ownership error, got %v", err)
	}
	if err := SetAutoRestart(int(s.ID), true); !errors.Is(err, ErrServerOwnedByOtherInstance) {
		t.Fatalf("set-auto-restart with stale copy: want ownership error, got %v", err)
	}
	if err := DeleteServerIfInactiveLocked(s); !errors.Is(err, ErrServerOwnedByOtherInstance) {
		t.Fatalf("delete with stale copy: want ownership error, got %v", err)
	}

	// row intact and owned by host-b throughout
	got := reloadRow(t, s.ID)
	if got.HostedOn == nil || *got.HostedOn != "host-b" {
		t.Fatalf("hosted_on = %v, want host-b", got.HostedOn)
	}
}

func TestClaimRunningServers_ForceAdoptRequiresKeypairProof(t *testing.T) {
	testutil.NewTestDB(t)
	identity(t, "host-a")

	f := &fakeWg{}
	f.active.Store("wg21") // a wg21 is live here
	f.privKeys.Store(map[string]string{"wg21": "KEY-LIVE"})
	f.install(t)

	// row claimed by host-b, same interface name, DIFFERENT keypair:
	// the live wg21 cannot be proof this host runs THAT row
	s := seedOwned(t, "wg21", owned("host-b"))
	s.PrivateKey = "KEY-ROW"
	if err := database.DB.Save(&s).Error; err != nil {
		t.Fatal(err)
	}

	ClaimRunningServers()

	if got := reloadRow(t, s.ID).HostedOn; got == nil || *got != "host-b" {
		t.Fatalf("host-a stole a host-b row on name-only proof: hosted_on=%v", got)
	}

	// now make the proof real: same keypair -> adopt via CAS
	if err := repository.SetServerHostedOn(s.ID, owned("host-b")); err != nil {
		t.Fatal(err)
	}
	fresh := reloadRow(t, s.ID)
	fresh.PrivateKey = "KEY-LIVE"
	if err := database.DB.Save(&fresh).Error; err != nil {
		t.Fatal(err)
	}
	ClaimRunningServers()
	if got := reloadRow(t, s.ID).HostedOn; got == nil || *got != "host-a" {
		t.Fatalf("matching keypair should adopt: hosted_on=%v", got)
	}
}
