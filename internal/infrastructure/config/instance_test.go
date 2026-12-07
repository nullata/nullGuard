// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package config

import (
	"os"
	"strings"
	"testing"
)

// optIn pins INSTANCE_NAME and clears the memoized identity for one test.
func optIn(t *testing.T, name string) {
	t.Helper()
	t.Setenv("INSTANCE_NAME", name)
	ForgetInstanceNameForTesting()
	t.Cleanup(ForgetInstanceNameForTesting)
}

func TestInstanceName(t *testing.T) {
	t.Run("explicit INSTANCE_NAME wins", func(t *testing.T) {
		optIn(t, "edge-router")
		if got := InstanceName(); got != "edge-router" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("trimmed", func(t *testing.T) {
		optIn(t, "  host-1  ")
		if got := InstanceName(); got != "host-1" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("auto resolves to hostname", func(t *testing.T) {
		optIn(t, "auto")
		if got := InstanceName(); got == "" {
			t.Skip("hostname not usable in this environment")
		} else if got != strings.TrimSpace(hostnameForTest(t)) {
			t.Fatalf("got %q, want hostname", got)
		}
	})

	t.Run("AUTO is case-insensitive", func(t *testing.T) {
		optIn(t, "AUTO")
		if got := InstanceName(); got == "" {
			t.Skip("hostname not usable in this environment")
		}
	})

	t.Run("invalid INSTANCE_NAME disables ownership", func(t *testing.T) {
		// No silent hostname fallback: a typo'd opt-in must not create a
		// second, unexpected identity with the machine's hostname.
		optIn(t, "bad name!")
		if got := InstanceName(); got != "" {
			t.Fatalf("got %q, want disabled", got)
		}
	})

	t.Run("oversized INSTANCE_NAME disables ownership", func(t *testing.T) {
		optIn(t, strings.Repeat("a", 65))
		if got := InstanceName(); got != "" {
			t.Fatalf("got %q, want disabled", got)
		}
	})

	t.Run("unset means ownership OFF (single-instance default)", func(t *testing.T) {
		// The regression that matters: a plain install (no INSTANCE_NAME)
		// must keep pre-#37 behavior forever, including in Docker where
		// the hostname is a container ID that changes on every recreate.
		optIn(t, "")
		if got := InstanceName(); got != "" {
			t.Fatalf("got %q, want disabled", got)
		}
		if OwnershipActive() {
			t.Fatal("OwnershipActive must be false when unset")
		}
	})
}

func TestIsValidInstanceName(t *testing.T) {
	ok := []string{"a", "host-1", "edge.router", strings.Repeat("a", 64)}
	for _, s := range ok {
		if !IsValidInstanceName(s) {
			t.Fatalf("%q should be valid", s)
		}
	}
	bad := []string{"", "-lead", "trail-", "bad name!", strings.Repeat("a", 65), "<script>", "h\u00e9st", "auto", "AUTO"}
	for _, s := range bad {
		if IsValidInstanceName(s) {
			t.Fatalf("%q should be invalid", s)
		}
	}
}

func hostnameForTest(t *testing.T) string {
	t.Helper()
	h, err := os.Hostname()
	if err != nil {
		t.Skip("no hostname")
	}
	return h
}
