// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package server

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/database"
	"nullguard/internal/testutil"
)

// fakeExec replaces the wg/wg-quick/ip exec seams for a test and records
// every invocation. It tracks per-interface concurrency so tests can assert
// that lifecycle operations never overlap on the same interface.
type fakeExec struct {
	mu      sync.Mutex
	seq     []string                 // ordered "<op> <target>" records
	active  map[string]int           // interface -> in-flight wg-quick/syncconf ops
	maxAct  map[string]int           // interface -> high-water mark of in-flight ops
	blockOn map[string]chan struct{} // if set, wg-quick for that iface waits

	activeIfaces atomic.Value // string: space-separated `wg show interfaces` output
	ipDeleteErr  error
	syncErr      error
	syncStdin    map[string]string // iface -> stdin of the last syncconf call
	setCalls     []string          // recorded `wg set` argv strings (PSK clear pass)
	setErr       error             // when set, every `wg set` fails with it
}

func newFakeExec() *fakeExec {
	f := &fakeExec{
		active:    map[string]int{},
		maxAct:    map[string]int{},
		blockOn:   map[string]chan struct{}{},
		syncStdin: map[string]string{},
		setCalls:  []string{},
	}
	f.activeIfaces.Store("")
	return f
}

// wgSet records a `wg set` invocation (the PSK clear pass) and fails when
// setErr is set. The argv string is recorded verbatim — PSK values must
// NEVER appear in it (only public keys and /dev/null), and a test asserting
// that is the point of recording the raw argv.
func (f *fakeExec) wgSet(args ...string) (string, error) {
	f.mu.Lock()
	f.seq = append(f.seq, "set "+strings.Join(args, " "))
	f.setCalls = append(f.setCalls, strings.Join(args, " "))
	err := f.setErr
	f.mu.Unlock()
	if err != nil {
		return "fake set failure", err
	}
	return "", nil
}

// setCallsOf returns the recorded `wg set` argv strings.
func (f *fakeExec) setCallsOf() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.setCalls))
	copy(out, f.setCalls)
	return out
}

// install swaps the package exec seams for the fake and restores them on
// cleanup.
func (f *fakeExec) install(t *testing.T) {
	t.Helper()

	realWgQuick, realIPDelete, realShow, realSync, realSet := execWgQuick, execIPLinkDelete, execWgShowInterfaces, execWgSyncConf, execWgSet
	execWgQuick = f.wgQuick
	execIPLinkDelete = f.ipLinkDelete
	execWgShowInterfaces = f.wgShowInterfaces
	execWgSyncConf = f.wgSyncConf
	execWgSet = f.wgSet

	t.Cleanup(func() {
		execWgQuick, execIPLinkDelete, execWgShowInterfaces, execWgSyncConf, execWgSet = realWgQuick, realIPDelete, realShow, realSync, realSet
	})
}

// ifaceOf extracts the interface name a wg-quick target refers to:
// either a bare name or a full config path (/some/dir/wg9.conf).
func ifaceOf(target string) string {
	base := filepath.Base(target)
	return strings.TrimSuffix(base, ".conf")
}

func (f *fakeExec) wgQuick(args ...string) (string, error) {
	op, target := args[0], args[1]
	iface := ifaceOf(target)

	f.mu.Lock()
	f.seq = append(f.seq, op+" "+target)
	f.active[iface]++
	if f.active[iface] > f.maxAct[iface] {
		f.maxAct[iface] = f.active[iface]
	}
	block := f.blockOn[iface]
	f.mu.Unlock()

	if block != nil {
		<-block // hold the operation until the test releases it
	}

	// simulate a little work so concurrent callers can actually overlap
	time.Sleep(2 * time.Millisecond)

	f.mu.Lock()
	f.active[iface]--
	f.mu.Unlock()

	// Mirror the real kernel: a successful wg-quick up/down changes which
	// interfaces `wg show interfaces` lists (the fake never errors, so on
	// success is always). Without this, an IsServerActive check after a
	// completed stop would still see the interface live, making "no exec
	// after stop" assertions vacuous. Tests that need a failing down
	// replace the seam and control the active set themselves.
	f.mutateActive(iface, op == "up")
	return "", nil
}

// mutateActive adds or removes iface from the fake `wg show interfaces`
// output, atomically.
func (f *fakeExec) mutateActive(iface string, add bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	current := strings.Fields(f.activeIfaces.Load().(string))
	out := current
	if add {
		for _, s := range current {
			if s == iface {
				return
			}
		}
		out = append(current, iface)
	} else {
		out = nil
		for _, s := range current {
			if s != iface {
				out = append(out, s)
			}
		}
	}
	f.activeIfaces.Store(strings.Join(out, " "))
}

func (f *fakeExec) ipLinkDelete(iface string) (string, error) {
	f.mu.Lock()
	f.seq = append(f.seq, "ip-link-delete "+iface)
	f.mu.Unlock()
	if f.ipDeleteErr != nil {
		return "fake ip failure", f.ipDeleteErr
	}
	return "", nil
}

// wgSyncConf records syncconf calls (op "sync <iface>") and captures the
// piped payload, which is what the apply tests assert on: the exact peer
// set that would reach the live interface.
func (f *fakeExec) wgSyncConf(iface, conf string) (string, error) {
	f.mu.Lock()
	f.seq = append(f.seq, "sync "+iface)
	f.active[iface]++
	if f.active[iface] > f.maxAct[iface] {
		f.maxAct[iface] = f.active[iface]
	}
	f.syncStdin[iface] = conf
	f.mu.Unlock()

	time.Sleep(2 * time.Millisecond)

	f.mu.Lock()
	f.active[iface]--
	err := f.syncErr
	f.mu.Unlock()
	if err != nil {
		return "fake: syncconf failure", err
	}
	return "", nil
}

// lastSyncPayload returns the captured stdin of the most recent syncconf
// for the interface ("" if none).
func (f *fakeExec) lastSyncPayload(iface string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.syncStdin[iface]
}

// setSyncErr arms (or clears) a syncconf failure. Callers must not hold f.mu.
func (f *fakeExec) setSyncErr(err error) {
	f.mu.Lock()
	f.syncErr = err
	f.mu.Unlock()
}

func (f *fakeExec) wgShowInterfaces() (string, error) {
	return f.activeIfaces.Load().(string), nil
}

func (f *fakeExec) setActive(ifaces string) { f.activeIfaces.Store(ifaces) }

func (f *fakeExec) maxConcurrent(iface string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maxAct[iface]
}

func (f *fakeExec) sequence() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seq...)
}

func (f *fakeExec) countOf(opPrefix, iface string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, s := range f.seq {
		i := strings.IndexByte(s, ' ')
		if i < 0 {
			continue
		}
		op, target := s[:i], s[i+1:]
		if op == opPrefix && ifaceOf(target) == iface {
			n++
		}
	}
	return n
}

// setupExecTest wires up the test DB + temp config dir + fake exec.
func setupExecTest(t *testing.T) *fakeExec {
	t.Helper()
	testutil.NewTestDB(t)
	t.Setenv("WG_SERVER_CONF_PATH", t.TempDir())
	f := newFakeExec()
	f.install(t)
	return f
}

// createServerRow inserts the server and back-fills its generated ID.
func createServerRow(t *testing.T, srv *domain.Server) {
	t.Helper()
	if err := database.DB.Create(srv).Error; err != nil {
		t.Fatalf("insert server: %v", err)
	}
}

func testServer(iface string) domain.Server {
	return domain.Server{
		InterfaceName: iface,
		Address:       "10.240.0.1/24",
		Port:          51820,
		PrivateKey:    "aAAACAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		PublicKey:     "pubkey",
		WANAddress:    "1.2.3.4",
	}
}

// Regression test for #14: lifecycle operations on the same interface must
// never run concurrently — previously Restart/Deploy/Stop and the
// fire-and-forget auto-restart could interleave wg-quick down/up calls.
func TestLifecycleOps_NeverOverlapOnSameInterface(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg7")
	srv := testServer("wg7")
	srv.AutoRestart = true

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			switch i % 3 {
			case 0:
				_ = RestartServerLocked(srv)
			case 1:
				_ = StopServerLocked(srv)
			default:
				_ = DeployServerLocked(srv)
			}
		}(i)
	}
	wg.Wait()

	if got := f.maxConcurrent("wg7"); got > 1 {
		t.Fatalf("wg-quick ops for wg7 ran up to %d-deep concurrently; per-interface lock failed (seq: %v)", got, f.sequence())
	}
}

// Different interfaces must not serialize on each other's locks — otherwise
// one slow restart would stall every other server.
func TestLifecycleOps_DifferentInterfacesDoNotBlockEachOther(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wgA wgB")

	releaseA := make(chan struct{})
	f.mu.Lock()
	f.blockOn["wgA"] = releaseA
	f.mu.Unlock()

	doneA := make(chan error, 1)
	go func() { doneA <- StopServerLocked(testServer("wgA")) }()

	// give the wgA op time to enter its blocked section
	time.Sleep(30 * time.Millisecond)

	doneB := make(chan error, 1)
	go func() { doneB <- StopServerLocked(testServer("wgB")) }()

	select {
	case err := <-doneB:
		if err != nil {
			t.Fatalf("wgB stop returned error while wgA was held: %v", err)
		}
	case <-time.After(2 * time.Second):
		close(releaseA)
		t.Fatal("wgB was blocked behind wgA's lock; locks must be per-interface")
	}

	close(releaseA)
	if err := <-doneA; err != nil {
		t.Fatalf("wgA stop returned error: %v", err)
	}
}

func TestRestartServerLocked_RunsStopThenStart(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg5")

	if err := RestartServerLocked(testServer("wg5")); err != nil {
		t.Fatalf("restart: %v", err)
	}

	seq := f.sequence()
	if len(seq) != 2 {
		t.Fatalf("expected exactly down+up, got %v", seq)
	}
	if !strings.HasPrefix(seq[0], "down ") || !strings.HasPrefix(seq[1], "up ") {
		t.Fatalf("expected down before up, got %v", seq)
	}
}

func TestRestartServerLocked_NotActiveReturnsErrServerNotActive(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("") // no live interfaces

	err := RestartServerLocked(testServer("wg5"))
	if !errors.Is(err, ErrServerNotActive) {
		t.Fatalf("err = %v, want ErrServerNotActive", err)
	}
	if len(f.sequence()) != 0 {
		t.Fatalf("no wg-quick calls expected when not active, got %v", f.sequence())
	}
}

func TestStopServerLocked_NotActiveReturnsErrServerNotActive(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("")

	err := StopServerLocked(testServer("wg5"))
	if !errors.Is(err, ErrServerNotActive) {
		t.Fatalf("err = %v, want ErrServerNotActive", err)
	}
	if len(f.sequence()) != 0 {
		t.Fatalf("no wg-quick calls expected when not active, got %v", f.sequence())
	}
}

func TestStopServerLocked_WgQuickFailureFallsBackToIPLinkDelete(t *testing.T) {
	f := setupExecTest(t)
	f.setActive("wg5") // still listed as live after the failed down -> fallback triggers

	origWgQuick := execWgQuick
	execWgQuick = func(args ...string) (string, error) {
		if args[0] == "down" {
			return "fake: something went wrong", errors.New("exit status 1")
		}
		return origWgQuick(args...)
	}

	if err := StopServerLocked(testServer("wg5")); err != nil {
		t.Fatalf("stop with fallback: %v", err)
	}
	if n := f.countOf("ip-link-delete", "wg5"); n != 1 {
		t.Fatalf("expected one ip link delete fallback, got %d (seq: %v)", n, f.sequence())
	}
}

// AutoRestartIfEnabled's serialization and flag-off coverage moved to
// applyclient_test.go for its successor, ApplyClientChanges.
