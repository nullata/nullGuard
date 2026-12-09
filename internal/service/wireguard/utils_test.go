// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package utils

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// WriteToFile is atomic (temp + rename): readers never observe a
// truncated file, and the requested mode is applied even when the target
// already existed with a looser one.

func TestWriteToFile_WritesAndModes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wg0.conf")

	if err := WriteToFile(path, "first\n", 0600); err != nil {
		t.Fatalf("write: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("mode=%o, want 0600", info.Mode().Perm())
	}
	data, _ := os.ReadFile(path)
	if string(data) != "first\n" {
		t.Fatalf("content=%q", data)
	}
}

func TestWriteToFile_TightensLooseMode(t *testing.T) {
	// os.WriteFile keeps the pre-existing mode; a conf holding a private
	// key must not linger at 0644 because someone created it by hand.
	dir := t.TempDir()
	path := filepath.Join(dir, "wg0.conf")
	if err := os.WriteFile(path, []byte("hand-made\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := WriteToFile(path, "managed\n", 0600); err != nil {
		t.Fatalf("write: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("mode=%o, want tightened to 0600", info.Mode().Perm())
	}
}

func TestWriteToFile_ReadersNeverSeePartialContent(t *testing.T) {
	// Hammer a large write while a reader loops: with truncate-then-write
	// the reader would occasionally observe an empty or short file; with
	// temp+rename every observed content is a complete old-or-new write.
	dir := t.TempDir()
	path := filepath.Join(dir, "big.conf")
	old := strings.Repeat("a", 64*1024)
	newContent := strings.Repeat("b", 64*1024)
	if err := WriteToFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	var badMu sync.Mutex
	var bad string
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			data, err := os.ReadFile(path)
			if err != nil {
				badMu.Lock()
				if bad == "" {
					bad = "read error: " + err.Error()
				}
				badMu.Unlock()
				return
			}
			s := string(data)
			if s != old && s != newContent {
				badMu.Lock()
				if bad == "" {
					bad = "observed torn content"
				}
				badMu.Unlock()
				return
			}
		}
	}()

	for i := 0; i < 30; i++ {
		content := old
		if i%2 == 1 {
			content = newContent
		}
		if err := WriteToFile(path, content, 0600); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	close(stop)
	wg.Wait()

	badMu.Lock()
	defer badMu.Unlock()
	if bad != "" {
		t.Fatal(bad)
	}
}

func TestWriteToFile_NoTempLitter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wg0.conf")
	if err := WriteToFile(path, "x\n", 0600); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "wg0.conf" {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("leftover files: %v", names)
	}
}

// GeneratePresharedKey (#44): a PSK is 32 bytes of crypto/rand,
// base64-encoded — byte-identical in shape to `wg genpsk` output. Any
// 32 bytes are valid (no clamping; that is genkey's job). A rand failure
// must be fatal: a half-entropy PSK must never be stored.
func TestGeneratePresharedKey_Shape(t *testing.T) {
	key, err := GeneratePresharedKey()
	if err != nil {
		t.Fatalf("GeneratePresharedKey: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		t.Fatalf("key is not standard base64 (%q): %v", key, err)
	}
	if len(raw) != 32 {
		t.Fatalf("decoded length = %d, want 32", len(raw))
	}
}

// Two consecutive keys must differ: a PSK that repeats across clients
// (or across regenerate calls) would defeat the point of the feature.
func TestGeneratePresharedKey_Unique(t *testing.T) {
	seen := make(map[string]bool, 8)
	for i := 0; i < 8; i++ {
		key, err := GeneratePresharedKey()
		if err != nil {
			t.Fatalf("GeneratePresharedKey: %v", err)
		}
		if seen[key] {
			t.Fatal("GeneratePresharedKey returned a duplicate key")
		}
		seen[key] = true
	}
}

// A crypto/rand failure must surface as an error, never a partial key.
// Mutation check: making the function ignore the rand error and return
// the zero key fails this test.
func TestGeneratePresharedKey_RandFailureIsFatal(t *testing.T) {
	orig := cr
	cr = failReader{}
	t.Cleanup(func() { cr = orig })

	key, err := GeneratePresharedKey()
	if err == nil {
		t.Fatalf("rand failure must error, got key %q", key)
	}
	if key != "" {
		t.Fatalf("failed generation must not return a key, got %q", key)
	}
}

type failReader struct{}

func (failReader) Read(p []byte) (int, error) { return 0, errors.New("rand broken") }
