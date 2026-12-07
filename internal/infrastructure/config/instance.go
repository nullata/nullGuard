// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package config

import (
	"log"
	"os"
	"regexp"
	"strings"
	"sync"
)

// InstanceName identifies *this* nullGuard process for server ownership
// (#37): the server.hosted_on column stores it, and every instance compares
// it against the row's value to decide what it may deploy or mutate.
//
// Ownership is OPT-IN via INSTANCE_NAME:
//
//	INSTANCE_NAME=<stable name>   ownership on, this is the identity
//	INSTANCE_NAME=auto            ownership on, identity = OS hostname
//	                              (a WARN if it looks like a container ID)
//	INSTANCE_NAME unset (default) ownership OFF — behavior is exactly
//	                              pre-#37 for every row, owned or not
//
// The default must be off: a single-instance Docker install that never
// heard of #37 would otherwise claim rows under its container ID, get a
// new container ID on the next `docker compose up`, and find every server
// marked Remote/409 with auto-start skipping them — the VPN silently down
// after a routine update. Only operators who deliberately run several
// instances against one database set INSTANCE_NAME, and for them the
// identity is stable by construction.
//
// Resolution is memoized per process; the reset hook exists for tests.

const maxInstanceNameLen = 64

// instanceNamePattern: hostname-ish, also used to reject values that could
// break out of UI labels (the name is rendered into <option> text).
var instanceNamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)

// containerIDPattern matches a Docker container ID (12 lowercase hex), the
// default hostname inside a container.
var containerIDPattern = regexp.MustCompile(`^[0-9a-f]{12}$`)

var (
	instanceOnce sync.Once
	instanceName string
)

// InstanceName returns this instance's ownership identity, or "" when
// ownership is disabled for this process (see the opt-in rule above).
func InstanceName() string {
	instanceOnce.Do(func() { instanceName = resolveInstanceName() })
	return instanceName
}

func resolveInstanceName() string {
	raw := strings.TrimSpace(os.Getenv("INSTANCE_NAME"))
	if raw == "" {
		// Ownership off: the overwhelmingly common case, no log spam.
		return ""
	}
	if strings.EqualFold(raw, "auto") {
		host, err := os.Hostname()
		if err != nil {
			log.Printf("Warning: INSTANCE_NAME=auto but hostname is unavailable (%v); "+
				"server ownership is disabled for this instance", err)
			return ""
		}
		host = strings.TrimSpace(host)
		if !instanceNamePattern.MatchString(host) || len(host) > maxInstanceNameLen {
			log.Printf("Warning: hostname %q is not usable as an instance name "+
				"(hostname-like, max %d chars); server ownership is disabled. "+
				"Set INSTANCE_NAME to a stable name.", host, maxInstanceNameLen)
			return ""
		}
		if containerIDPattern.MatchString(host) {
			log.Printf("Warning: INSTANCE_NAME=auto resolves to the Docker container ID %q, "+
				"which changes whenever the container is recreated and would orphan any "+
				"server this instance owns. Set INSTANCE_NAME to a stable per-host value "+
				"(compose: environment INSTANCE_NAME, or hostname:).", host)
		}
		return host
	}
	if !instanceNamePattern.MatchString(raw) || len(raw) > maxInstanceNameLen {
		log.Printf("Warning: INSTANCE_NAME=%q is not a valid instance name "+
			"(hostname-like, max %d chars, or the literal \"auto\"); "+
			"server ownership is disabled for this instance", raw, maxInstanceNameLen)
		return ""
	}
	return raw
}

// ForgetInstanceNameForTesting clears the memoized identity so tests in
// other packages can pin INSTANCE_NAME with t.Setenv and re-resolve.
// Production code must never call it.
func ForgetInstanceNameForTesting() {
	instanceOnce = sync.Once{}
	instanceName = ""
}

// IsValidInstanceName reports whether name can be used as an instance
// identity: hostname-like, max 64 chars. Used by the reassign endpoint
// (#37) so a hostile or typo'd hosted_on value can never reach the UI,
// where instance names render into option/label text. "auto" is excluded:
// it is a directive, not an identity, and storing it as an owner would be
// a trap.
func IsValidInstanceName(name string) bool {
	if strings.EqualFold(name, "auto") {
		return false
	}
	return instanceNamePattern.MatchString(name) && len(name) <= maxInstanceNameLen
}

// OwnershipActive reports whether server-ownership enforcement applies to
// this instance: only when INSTANCE_NAME opted in (see header). When false,
// hosted_on is neither written nor enforced — EXCEPT that a row carrying a
// hosted_on value is treated as foreign by the write guards (a mixed fleet
// with a pre-#37 or non-opted instance is unsupported; see README).
func OwnershipActive() bool {
	return InstanceName() != ""
}
