package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// State tracks one-time decisions the app must not ask about again.
type State struct {
	FirstRunCompletedAt  string `json:"first_run_completed_at,omitempty"`
	PathInstallAsked     bool   `json:"path_install_asked"`
	PathInstalled        bool   `json:"path_installed"`
	PathInstallDecidedAt string `json:"path_install_decided_at,omitempty"`

	// Self-update check cache (internal/selfupdate, TUI startup notice) -
	// lets the app show "a new version is available" without re-querying
	// GitHub's release API on every single launch.
	LastUpdateCheckAt  string `json:"last_update_check_at,omitempty"`
	LatestKnownVersion string `json:"latest_known_version,omitempty"`

	// Third-party tool (adb/scrcpy) update check cache - same idea as the
	// self-update one above, just against Google's/scrcpy's own release
	// info instead of this project's.
	LastToolsUpdateCheckAt string `json:"last_tools_update_check_at,omitempty"`
	ADBLatestKnown         string `json:"adb_latest_known,omitempty"`
	ScrcpyLatestKnown      string `json:"scrcpy_latest_known,omitempty"`
}

// IsFirstRun reports whether the app has never completed its first-run flow.
func (s State) IsFirstRun() bool {
	return s.FirstRunCompletedAt == ""
}

// LoadState reads state.json, returning a zero-value State if it does not
// exist yet (i.e. this is the first run).
//
// Every command loads this file during initialization, so a damaged one must
// not lock the whole tool out - it only holds a cache and a few one-time
// decisions. Two cases are therefore tolerated instead of reported:
//   - leftovers after the first complete JSON document (what an interrupted
//     or overlapping write leaves behind): the first document is used;
//   - a file that cannot be parsed at all (including an empty one): it is
//     moved aside as state.json.corrupt and the app starts from a zero State.
func LoadState(p Paths) (State, error) {
	var data []byte
	err := retryTransient(func() (err error) {
		data, err = os.ReadFile(p.StateFile)
		return err
	})
	if os.IsNotExist(err) {
		return State{}, nil
	}
	if err != nil {
		return State{}, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return State{}, nil
	}

	var s State
	// A Decoder stops after the first top-level value instead of rejecting
	// whatever follows it, as json.Unmarshal does.
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&s); err != nil {
		// Best-effort: keep the bytes for inspection. If the move fails the
		// next SaveState overwrites the file anyway.
		_ = os.Rename(p.StateFile, p.StateFile+".corrupt")
		return State{}, nil
	}
	return s, nil
}

// SaveState writes state.json. The write is atomic (temp file + rename), so
// a concurrent reader - or a second writer, e.g. the TUI's self-update and
// tool-update checks which both fire at startup - only ever sees one
// complete document, never a truncated or interleaved one.
func SaveState(p Paths, s State) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(p.StateFile, data, 0o644)
}

// stateMu serializes UpdateState's read-modify-write within this process.
var stateMu sync.Mutex

// UpdateState applies mutate to the state currently on disk (not to a copy
// taken earlier) and saves the result, returning it. Use it instead of
// SaveState when only some fields change: the background checks each hold a
// snapshot from startup, and saving that whole snapshot would silently
// revert whatever another check stored in the meantime.
func UpdateState(p Paths, mutate func(*State)) (State, error) {
	stateMu.Lock()
	defer stateMu.Unlock()

	s, err := LoadState(p)
	if err != nil {
		return State{}, err
	}
	mutate(&s)
	return s, SaveState(p, s)
}

// writeFileAtomic replaces path with data by writing a temp file next to it
// and renaming that over the target.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := retryTransient(func() error { return os.Rename(tmpName, path) }); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// Windows refuses to open a file while another handle is renaming over it,
// and refuses the rename while another handle has the file open (Go opens
// files without FILE_SHARE_DELETE), reporting "The process cannot access the
// file because it is being used by another process". Both last only
// milliseconds - e.g. a CLI command reading state.json just as the TUI saves
// it - so those two calls are retried briefly instead of failing the command.
var (
	retryTransientOS    = runtime.GOOS == "windows"
	retryTransientTries = 40
	retryTransientDelay = 5 * time.Millisecond
)

// retryTransient runs op, and on Windows runs it again for a short while if
// it keeps failing. A missing file is a real answer, not a transient one.
func retryTransient(op func() error) error {
	err := op()
	if !retryTransientOS {
		return err
	}
	for i := 0; i < retryTransientTries && err != nil && !errors.Is(err, fs.ErrNotExist); i++ {
		time.Sleep(retryTransientDelay)
		err = op()
	}
	return err
}

// MarkFirstRunComplete stamps the current time as the first-run completion
// time, persisting the change.
func MarkFirstRunComplete(p Paths, s State) (State, error) {
	s.FirstRunCompletedAt = time.Now().UTC().Format(time.RFC3339)
	return s, SaveState(p, s)
}
