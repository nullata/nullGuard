// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package config

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

// captureLog redirects the standard logger for the duration of the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	})
	return &buf
}

// #31: an unset or non-numeric value must fall back with a warning, never
// exit the process (the old log.Fatalf killed nullGuard the first time the
// Create Server page read an unset optional variable).
func TestGetEnvInt(t *testing.T) {
	cases := []struct {
		name     string
		value    string // "" = unset
		want     int
		wantWarn string
	}{
		{"valid", "51999", 51999, ""},
		{"zero is valid", "0", 0, ""},
		{"unset falls back", "", 42, "TEST_ENV_INT is not set, using default 42"},
		{"non-numeric falls back", "30s", 42, `TEST_ENV_INT="30s" is not a valid integer, using default 42`},
		{"whitespace is invalid", " 30", 42, "not a valid integer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			buf := captureLog(t)
			t.Setenv("TEST_ENV_INT", tc.value)

			if got := GetEnvInt("TEST_ENV_INT", 42); got != tc.want {
				t.Fatalf("GetEnvInt = %d, want %d", got, tc.want)
			}
			logged := buf.String()
			if tc.wantWarn == "" {
				if logged != "" {
					t.Fatalf("unexpected log output: %q", logged)
				}
				return
			}
			if !strings.Contains(logged, "Warning: ") || !strings.Contains(logged, tc.wantWarn) {
				t.Fatalf("log = %q, want a warning containing %q", logged, tc.wantWarn)
			}
		})
	}
}
