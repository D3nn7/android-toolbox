package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func statePaths(t *testing.T) Paths {
	t.Helper()
	dir := t.TempDir()
	return Paths{StateFile: filepath.Join(dir, "state.json")}
}

func TestLoadStateReturnsZeroValueWhenMissing(t *testing.T) {
	p := statePaths(t)

	s, err := LoadState(p)
	if err != nil {
		t.Fatalf("LoadState returned an error: %v", err)
	}
	if !s.IsFirstRun() {
		t.Errorf("expected a missing state file to report IsFirstRun() == true")
	}
}

func TestSaveAndLoadStateRoundTrip(t *testing.T) {
	p := statePaths(t)

	want := State{
		PathInstallAsked:   true,
		PathInstalled:      true,
		LatestKnownVersion: "1.2.3",
	}
	if err := SaveState(p, want); err != nil {
		t.Fatalf("SaveState returned an error: %v", err)
	}

	got, err := LoadState(p)
	if err != nil {
		t.Fatalf("LoadState returned an error: %v", err)
	}
	if got != want {
		t.Fatalf("round trip mismatch: got %+v, want %+v", got, want)
	}
}

func TestMarkFirstRunCompleteEndsFirstRun(t *testing.T) {
	p := statePaths(t)

	s, err := MarkFirstRunComplete(p, State{})
	if err != nil {
		t.Fatalf("MarkFirstRunComplete returned an error: %v", err)
	}
	if s.IsFirstRun() {
		t.Fatal("expected IsFirstRun() to be false after MarkFirstRunComplete")
	}
	if s.FirstRunCompletedAt == "" {
		t.Fatal("expected FirstRunCompletedAt to be set")
	}

	persisted, err := LoadState(p)
	if err != nil {
		t.Fatalf("LoadState returned an error: %v", err)
	}
	if persisted != s {
		t.Fatalf("expected the persisted state to match the returned state, got %+v vs %+v", persisted, s)
	}
}

// A write that was cut short by a second writer leaves the newer, shorter
// document followed by the tail of the older, longer one - the exact shape
// behind `invalid character '}' after top-level value`. The first value is
// complete and current, so it must load.
func TestLoadStateSalvagesATornFile(t *testing.T) {
	p := statePaths(t)
	torn := "{\n  \"path_install_asked\": true,\n  \"latest_known_version\": \"1.2.3\"\n}\n  \"scrcpy_latest_known\": \"v4.1\"\n}"
	if err := os.WriteFile(p.StateFile, []byte(torn), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := LoadState(p)
	if err != nil {
		t.Fatalf("LoadState returned an error for a torn file: %v", err)
	}
	if !got.PathInstallAsked || got.LatestKnownVersion != "1.2.3" {
		t.Fatalf("expected the first document to survive, got %+v", got)
	}
}

func TestLoadStateTreatsAnEmptyFileAsFresh(t *testing.T) {
	p := statePaths(t)
	if err := os.WriteFile(p.StateFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := LoadState(p)
	if err != nil {
		t.Fatalf("LoadState returned an error for an empty file: %v", err)
	}
	if got != (State{}) {
		t.Fatalf("expected a zero State, got %+v", got)
	}
}

// State is a cache plus a few one-time decisions: losing it is a nuisance,
// but a state file nobody can parse must not lock every command out (each
// one loads it during initialization). The bytes are kept for inspection.
func TestLoadStateSetsAnUnreadableFileAsideAndStartsFresh(t *testing.T) {
	p := statePaths(t)
	junk := "{\n  \"path_install_asked\": tr"
	if err := os.WriteFile(p.StateFile, []byte(junk), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := LoadState(p)
	if err != nil {
		t.Fatalf("LoadState returned an error for an unreadable file: %v", err)
	}
	if got != (State{}) {
		t.Fatalf("expected a zero State, got %+v", got)
	}
	kept, err := os.ReadFile(p.StateFile + ".corrupt")
	if err != nil {
		t.Fatalf("expected the unreadable file to be kept as state.json.corrupt: %v", err)
	}
	if string(kept) != junk {
		t.Fatalf("backup content mismatch: %q", kept)
	}
	if _, err := os.Stat(p.StateFile); !os.IsNotExist(err) {
		t.Fatalf("expected the unreadable state.json to be moved away, stat err = %v", err)
	}
}

// Two writers with documents of different length (the self-update and the
// tool-update check both fire at TUI start) used to be able to leave a torn
// file; readers must only ever see one complete document.
func TestSaveStateIsAtomicUnderConcurrentWriters(t *testing.T) {
	p := statePaths(t)
	short := State{PathInstallAsked: true}
	long := State{
		FirstRunCompletedAt:    "2026-12-15T13:20:59Z",
		LastUpdateCheckAt:      "2026-12-15T13:23:19Z",
		LatestKnownVersion:     "1.0.6",
		LastToolsUpdateCheckAt: "2026-12-15T13:22:54Z",
		ADBLatestKnown:         "\"7307d49\"",
		ScrcpyLatestKnown:      "v4.1",
	}
	if err := SaveState(p, short); err != nil {
		t.Fatal(err)
	}

	const rounds = 150
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	report := func(err error) {
		select {
		case errs <- err:
		default:
		}
	}
	for _, s := range []State{short, long} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				if err := SaveState(p, s); err != nil {
					report(err)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < rounds*2; i++ {
			// Read the raw file (through the same retrying read LoadState uses):
			// LoadState's own tolerance must not hide a tear.
			var data []byte
			err := retryTransient(func() (err error) {
				data, err = os.ReadFile(p.StateFile)
				return err
			})
			if err != nil {
				report(err)
				return
			}
			var s State
			if err := json.Unmarshal(data, &s); err != nil {
				report(fmt.Errorf("reader saw a torn state.json: %w (%q)", err, data))
				return
			}
		}
	}()
	wg.Wait()
	close(errs)
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
}

// The two background checks each hold a snapshot taken at startup; saving
// that whole snapshot would silently revert whatever the other one stored.
// Each writer appends to its own field, so a single lost read-modify-write
// shows up as a missing character at the end.
func TestUpdateStateKeepsChangesFromOtherWriters(t *testing.T) {
	p := statePaths(t)
	if err := SaveState(p, State{PathInstallAsked: true}); err != nil {
		t.Fatal(err)
	}

	const rounds = 150
	var wg sync.WaitGroup
	for _, add := range []func(*State){
		func(s *State) { s.LatestKnownVersion += "a" },
		func(s *State) { s.ScrcpyLatestKnown += "b" },
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				if _, err := UpdateState(p, add); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()

	got, err := LoadState(p)
	if err != nil {
		t.Fatal(err)
	}
	want := State{
		PathInstallAsked:   true,
		LatestKnownVersion: strings.Repeat("a", rounds),
		ScrcpyLatestKnown:  strings.Repeat("b", rounds),
	}
	if got != want {
		t.Fatalf("lost updates: got %d a's / %d b's, want %d each",
			len(got.LatestKnownVersion), len(got.ScrcpyLatestKnown), rounds)
	}
}

// Windows-only in practice (see retryTransient), exercised everywhere by
// switching it on.
func TestRetryTransientRetriesUntilTheOperationSucceeds(t *testing.T) {
	oldOS, oldDelay := retryTransientOS, retryTransientDelay
	retryTransientOS, retryTransientDelay = true, 0
	t.Cleanup(func() { retryTransientOS, retryTransientDelay = oldOS, oldDelay })

	calls := 0
	err := retryTransient(func() error {
		calls++
		if calls < 4 {
			return errors.New("The process cannot access the file because it is being used by another process.")
		}
		return nil
	})
	if err != nil || calls != 4 {
		t.Fatalf("err = %v after %d calls, want success on the 4th", err, calls)
	}
}

func TestRetryTransientGivesUpAndDoesNotRetryAMissingFile(t *testing.T) {
	oldOS, oldDelay := retryTransientOS, retryTransientDelay
	retryTransientOS, retryTransientDelay = true, 0
	t.Cleanup(func() { retryTransientOS, retryTransientDelay = oldOS, oldDelay })

	calls := 0
	busy := errors.New("busy")
	if err := retryTransient(func() error { calls++; return busy }); err != busy || calls != retryTransientTries+1 {
		t.Fatalf("err = %v after %d calls, want busy after %d", err, calls, retryTransientTries+1)
	}

	calls = 0
	if err := retryTransient(func() error { calls++; return fs.ErrNotExist }); !errors.Is(err, fs.ErrNotExist) || calls != 1 {
		t.Fatalf("err = %v after %d calls, want a single attempt for a missing file", err, calls)
	}
}

func TestRetryTransientRunsOnceOutsideWindows(t *testing.T) {
	oldOS := retryTransientOS
	retryTransientOS = false
	t.Cleanup(func() { retryTransientOS = oldOS })

	calls := 0
	if err := retryTransient(func() error { calls++; return errors.New("busy") }); err == nil || calls != 1 {
		t.Fatalf("err = %v after %d calls, want one failed attempt", err, calls)
	}
}
