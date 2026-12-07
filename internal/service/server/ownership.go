// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package server

// Server ownership across instances (#37).
//
// Two nullGuard instances can share one database, but a WireGuard interface
// is a per-host kernel object: only the instance running on the host where
// wg0 lives can bring it up, restart it, or push peers to it with
// `wg syncconf`. Before this, the `server` row had no owner, so instance B
// reported a server deployed on host A as inactive and let an admin deploy
// the same keypair/port a second time, and client mutations on B updated the
// DB while host A's live interface kept serving the old (possibly revoked)
// peer set.
//
// server.hosted_on stores the identity of the owning instance
// (config.InstanceName): the ONLY instance allowed to run lifecycle
// operations or client mutations for that row. NULL means unassigned; the
// first deploy claims it atomically.
//
// Enforcement lives in the service layer, not the handlers, so every path —
// web and API, including the auto-restart apply — is covered. Where a guard
// is only a UX nicety (read paths), it is omitted: reads are safe from any
// instance.

import (
	"errors"
	"fmt"
	"log"
	"strings"

	"nullguard/internal/api/http/models"
	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/config"
	"nullguard/internal/repository"
)

// ErrServerOwnedByOtherInstance is returned when this instance tries to
// mutate a server owned by a different one. Handlers map it to 409.
// ErrServerUnassigned is reserved for operations that require an owner
// where none exists (currently none: deploy claims).
var (
	ErrServerOwnedByOtherInstance = errors.New("server is hosted on another instance")
)

// ownedByMe reports whether this instance may touch the server: either no
// owner is recorded (unassigned: first deploy wins) or the recorded owner is
// this instance. When ownership is inactive for this process (no usable
// instance name), every server is treated as owned — behavior is exactly
// pre-#37.
func ownedByMe(server domain.Server) bool {
	if !config.OwnershipActive() {
		// Ownership is off for this instance (single-instance mode). A row
		// that nonetheless carries hosted_on means SOME other instance
		// opted in on the shared database: refuse to write from here rather
		// than silently trample claims we cannot even interpret. Rows stay
		// readable (reads are never guarded); mixed opted-in / opted-out
		// fleets are unsupported and the fix is to set INSTANCE_NAME here
		// or point at a different database.
		return server.HostedOn == nil
	}
	return server.HostedOn == nil || *server.HostedOn == config.InstanceName()
}

// AssertServerOwnership returns ErrServerOwnedByOtherInstance (wrapped with
// the owner's name for the HTTP message) when server is owned elsewhere.
// Call it before any operation that writes wg state or client rows.
func AssertServerOwnership(server domain.Server) error {
	if ownedByMe(server) {
		return nil
	}
	owner := ""
	if server.HostedOn != nil {
		owner = *server.HostedOn
	}
	if me := config.InstanceName(); me != "" {
		return fmt.Errorf("%w: %s (this instance is %s)",
			ErrServerOwnedByOtherInstance, owner, me)
	}
	return fmt.Errorf("%w: %s (this instance has no identity — set INSTANCE_NAME to manage it)",
		ErrServerOwnedByOtherInstance, owner)
}

// ClaimOwnership assigns this instance as the owner of server unless another
// instance already owns it. Called inside the per-interface lock, before any
// wg command, so the claim and the deploy are one critical section locally,
// while the conditional UPDATE in the repository serializes claims across
// instances.
func ClaimOwnership(server domain.Server) error {
	if !config.OwnershipActive() {
		return nil
	}
	// ClaimServerOwnership returns (true, nil) for both a fresh claim and a
	// re-claim by the current owner, and ErrServerClaimed for foreign-owned
	// rows; the caller (deploy) has already passed AssertServerOwnership, so
	// a foreign claim here means another instance won the race between the
	// assert and the claim — surfaced as an error, the deploy does not run.
	ok, err := repository.ClaimServerOwnership(server.ID, config.InstanceName())
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: failed to claim ownership of %s", ErrServerOwnedByOtherInstance, server.InterfaceName)
	}
	log.Printf("Ownership: this instance (%s) owns %s", config.InstanceName(), server.InterfaceName)
	return nil
}

// ReleaseOwnership clears this instance's claim on server (reassign /
// decommission path, #37). Column-only: no wg command — a released server
// simply stops being auto-started and stops being mutable here until some
// instance claims it.
func ReleaseOwnership(server domain.Server) error {
	if !config.OwnershipActive() {
		return nil
	}
	return repository.ReleaseServerOwnership(server.ID, config.InstanceName())
}

// ReassignOwnership forcibly moves ownership to target ("" clears it),
// regardless of the current holder — the admin-driven reassign endpoint's
// service entry (#37). The endpoint is the only sanctioned way to move a
// server between hosts: it rewrites the column and never touches wg, so the
// old host's live interface is left running (deliberately: stopping it is a
// separate, host-local action an admin takes on that host, and a host that
// is being decommissioned may be unreachable).
func ReassignOwnership(server domain.Server, target string) error {
	if !config.OwnershipActive() {
		return fmt.Errorf("server ownership is disabled for this instance " +
			"(no usable instance name; set INSTANCE_NAME)")
	}
	var t *string
	if target != "" {
		t = &target
	}
	return repository.SetServerHostedOn(server.ID, t)
}

// ServerWithHost is a ServerBasic annotated for display (#37): Remote is
// true when another instance owns the server and HostLabel then carries the
// owner's name (rendered as "wg1(10.1.0.1/24) — hosted on host-b" in the
// searchable select). Servers this instance owns, or unclaimed servers any
// instance may deploy, get Remote=false — the select stays uncluttered for
// the common single-instance case. The page handlers decorate their lists
// with it so templates never deref pointers or compare identities.
type ServerWithHost struct {
	models.ServerBasic
	HostLabel string
	Remote    bool
}

func DecorateServersForHost(list []models.ServerBasic) []ServerWithHost {
	out := make([]ServerWithHost, 0, len(list))
	for _, s := range list {
		d := ServerWithHost{ServerBasic: s}
		if !ownedByMeBasic(s) {
			d.Remote = true
			d.HostLabel = HostOfBasic(s)
		}
		out = append(out, d)
	}
	return out
}

func ownedByMeBasic(s models.ServerBasic) bool {
	if !config.OwnershipActive() {
		// mirrors ownedByMe: a hosted_on value set by another instance is
		// foreign even when this instance has no identity of its own
		return s.HostedOn == nil
	}
	return s.HostedOn == nil || *s.HostedOn == config.InstanceName()
}

func HostOfBasic(s models.ServerBasic) string {
	if s.HostedOn == nil {
		return ""
	}
	return *s.HostedOn
}

// HostOf returns the owning instance name, "" when unassigned.
func HostOf(server domain.Server) string {
	if server.HostedOn == nil {
		return ""
	}
	return *server.HostedOn
}

// IsLocalHost reports whether this instance owns (or can claim) server.
// Handlers and templates use it to label foreign servers and disable their
// lifecycle controls instead of offering a deploy that would create a
// duplicate keypair on a second host.
func IsLocalHost(server domain.Server) bool {
	return ownedByMe(server)
}

// ClaimRunningServers adopts ownership of servers whose interface is
// currently live ON THIS HOST (#37 migration + split-brain recovery):
//
//	unclaimed rows live here   -> conditional claim (race-safe vs another
//	                              instance adopting the same row)
//	foreign-owned rows live here -> FORCE-adopt, but only when the live
//	                              interface is provably THIS row: the
//	                              private key of the running interface
//	                              (`wg show <iface> private-key`) must
//	                              equal the row's PrivateKey. Name-only
//	                              proof is not enough — a leftover wg0
//	                              from a deleted row, a hand-made wg0, or
//	                              an interface belonging to a different
//	                              database would otherwise make this host
//	                              steal a row genuinely live on host A,
//	                              and the two hosts would ping-pong the
//	                              claim once per restart. With the key
//	                              match the only way to reach force-adopt
//	                              is both hosts really running the same
//	                              keypair (or the old owner host being
//	                              gone) — either way the loud warning
//	                              names reassign-server as the fix.
//	                              The claim is a compare-and-set against
//	                              the owner value we just read, so a
//	                              reassign landing in between is never
//	                              overwritten. Keys are compared, never
//	                              logged.
//
// It runs once at startup, after migrations and before auto-start, so the
// auto-start filter on hosted_on sees the right rows.
func ClaimRunningServers() {
	if !config.OwnershipActive() {
		return
	}

	servers, err := GetFullServerList()
	if err != nil {
		log.Printf("Ownership claim pass: failed to fetch servers: %v", err)
		return
	}

	me := config.InstanceName()
	adopted := 0
	for _, srv := range servers {
		if srv.HostedOn != nil && *srv.HostedOn == me {
			continue // already ours
		}

		active, err := IsServerActive(srv)
		if err != nil {
			log.Printf("Ownership claim pass: status check failed for %s: %v", srv.InterfaceName, err)
			continue
		}
		if !active {
			continue // not running here: nothing to adopt
		}

		if srv.HostedOn != nil {
			if !interfaceMatchesRow(srv) {
				log.Printf("Ownership claim pass: WARNING %s is live on this host and owned by %q, "+
					"but the running interface does not match this row's keypair — leaving the claim alone. "+
					"A stale/hand-made interface of this name is not proof this host runs the server.",
					srv.InterfaceName, *srv.HostedOn)
				continue
			}
			log.Printf("Ownership claim pass: WARNING %s (keypair matches) is live on this host but owned by %q — "+
				"adopting for this instance (%s). If %q is still a live instance that owns %s, "+
				"stop it here first and reassign via POST /api/v1/reassign-server.",
				srv.InterfaceName, *srv.HostedOn, me, *srv.HostedOn, srv.InterfaceName)
			adoptedHere, err := repository.ClaimServerOwnershipCAS(srv.ID, *srv.HostedOn, me)
			if err != nil {
				log.Printf("Ownership claim pass: force-adopt failed for %s: %v", srv.InterfaceName, err)
				continue
			}
			if !adoptedHere {
				log.Printf("Ownership claim pass: force-adopt skipped for %s: owner changed under us", srv.InterfaceName)
				continue
			}
			adopted++
			continue
		}

		if _, err := repository.ClaimServerOwnership(srv.ID, me); err != nil {
			var claimedErr repository.ErrServerClaimed
			if errors.As(err, &claimedErr) {
				log.Printf("Ownership claim pass: %s already claimed by %s", srv.InterfaceName, claimedErr.Owner)
				continue
			}
			log.Printf("Ownership claim pass: claim failed for %s: %v", srv.InterfaceName, err)
			continue
		}
		log.Printf("Ownership claim pass: adopted %s (interface live on this host)", srv.InterfaceName)
		adopted++
	}
	if adopted > 0 {
		log.Printf("Ownership claim pass: adopted %d server(s) for instance %s", adopted, me)
	}
}

// interfaceMatchesRow reports whether the live interface of srv's name on
// THIS host was started from srv's keypair (#37). Compares the stored
// PrivateKey with `wg show <iface> private-key`. On any failure (old
// wireguard-tools without the subcommand, unreadable output) it returns
// false: force-adopt requires positive proof, and refusing to adopt keeps
// the status quo (loud warning, admin decides via reassign).
func interfaceMatchesRow(srv domain.Server) bool {
	out, err := execWgShowPrivateKey(srv.InterfaceName)
	if err != nil {
		return false
	}
	got := strings.TrimSpace(out)
	want := strings.TrimSpace(srv.PrivateKey)
	return got != "" && want != "" && got == want
}
