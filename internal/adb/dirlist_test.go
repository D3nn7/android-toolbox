package adb

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func TestParseDirListingSortsFoldersFirstThenCaseInsensitive(t *testing.T) {
	out := "f zebra.txt\r\nd Movies\r\nf Apple.txt\r\nd alarms\r\nf apple.txt\r\nd DCIM\r\n"
	got, err := parseDirListing(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []DirEntry{
		{"alarms", true}, {"DCIM", true}, {"Movies", true},
		{"Apple.txt", false}, {"apple.txt", false}, {"zebra.txt", false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
}

func TestParseDirListingKeepsOddNamesVerbatim(t *testing.T) {
	got, err := parseDirListing("f my  file (1).apk\nd  leading space\nf d lookalike\n")
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, e := range got {
		names = append(names, e.Name)
	}
	want := []string{" leading space", "d lookalike", "my  file (1).apk"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("got %q, want %q", names, want)
	}
}

func TestParseDirListingEmptyFolderIsNotAnError(t *testing.T) {
	for _, out := range []string{"", "\n", "\r\n"} {
		got, err := parseDirListing(out)
		if err != nil || len(got) != 0 {
			t.Errorf("parseDirListing(%q) = %v, %v; want an empty listing", out, got, err)
		}
	}
}

func TestParseDirListingReportsErrors(t *testing.T) {
	for out, want := range map[string]string{
		"E denied\n":                            ErrPermissionDenied.Error(),
		"E missing\r\n":                         ErrNoSuchFolder.Error(),
		"error: device offline\n":               "error: device offline",
		"error: no devices/emulators found\r\n": "error: no devices/emulators found",
	} {
		_, err := parseDirListing(out)
		if err == nil || err.Error() != want {
			t.Errorf("parseDirListing(%q) error = %v, want %q", out, err, want)
		}
	}
	if _, err := parseDirListing("E missing\n"); !errors.Is(err, ErrNoSuchFolder) {
		t.Errorf("expected ErrNoSuchFolder to be matchable with errors.Is, got %v", err)
	}
}

func TestParseDirListingIgnoresNoiseAroundRealEntries(t *testing.T) {
	got, err := parseDirListing("* daemon started successfully\nd Download\nf a.txt\n")
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v, %v; want the 2 real entries", got, err)
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"/sdcard":         `'/sdcard'`,
		"/sdcard/My Pics": `'/sdcard/My Pics'`,
		"/a/it's":         `'/a/it'\''s'`,
		"/a/$HOME/`x`":    "'/a/$HOME/`x`'",
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

// runScript executes dirListScript the way the device's shell would - on the
// host's own POSIX shell - against a real folder. The script sticks to
// builtins every POSIX shell (Android's mksh included) shares, so this is
// the closest thing to the real device available without one.
func runScript(t *testing.T, dir string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on PATH")
	}
	out, err := exec.Command(sh, "-c", dirListScript(dir)).CombinedOutput()
	if err != nil {
		t.Fatalf("script failed: %v\n%s", err, out)
	}
	return string(out)
}

func TestDirListScriptListsFoldersFilesAndSymlinks(t *testing.T) {
	root := t.TempDir()
	// A name that would break an unquoted script: spaces, a quote, a dollar.
	const trickyName = "it's $HOME & more"
	tricky := filepath.Join(root, trickyName)
	for _, d := range []string{"Download", "DCIM", trickyName} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"b.txt", "a file.apk", ".hidden", "Download/in.txt"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// /sdcard on a real device is exactly this: a symlink to a folder.
	if err := os.Symlink(filepath.Join(root, "Download"), filepath.Join(root, "sdcard")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if err := os.Symlink(filepath.Join(root, "gone"), filepath.Join(root, "broken")); err != nil {
		t.Fatal(err)
	}

	got, err := parseDirListing(runScript(t, root))
	if err != nil {
		t.Fatal(err)
	}
	want := []DirEntry{
		{"DCIM", true}, {"Download", true}, {"it's $HOME & more", true}, {"sdcard", true},
		{"a file.apk", false}, {"b.txt", false}, {"broken", false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}

	// The tricky folder itself must be enterable through the quoting.
	if _, err := parseDirListing(runScript(t, tricky)); err != nil {
		t.Fatalf("listing the oddly named folder failed: %v", err)
	}
}

func TestDirListScriptReportsMissingAndEmptyFolders(t *testing.T) {
	root := t.TempDir()

	if _, err := parseDirListing(runScript(t, filepath.Join(root, "nope"))); err == nil || !errors.Is(err, ErrNoSuchFolder) {
		t.Fatalf("missing folder: err = %v, want ErrNoSuchFolder", err)
	}
	got, err := parseDirListing(runScript(t, root))
	if err != nil || len(got) != 0 {
		t.Fatalf("empty folder: got %v, %v; want an empty listing", got, err)
	}
}

// fakeADB writes an "adb" that, like the real one, takes `-s <serial> shell
// <command>` and runs the command in a shell - here the host's - so ListDir
// is exercised end to end including how the script is passed as one argument.
func fakeADB(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	path := filepath.Join(t.TempDir(), "adb")
	script := "#!/bin/sh\n[ \"$1\" = -s ] && [ \"$3\" = shell ] || { echo \"error: unexpected args: $*\"; exit 1; }\nexec sh -c \"$4\"\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestClientListDirEndToEnd(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "Pictures"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	c := New(fakeADB(t))
	got, err := c.ListDir(context.Background(), "SERIAL1", root)
	if err != nil {
		t.Fatal(err)
	}
	want := []DirEntry{{"Pictures", true}, {"notes.txt", false}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	if _, err := c.ListDir(context.Background(), "SERIAL1", filepath.Join(root, "nope")); err == nil || !errors.Is(err, ErrNoSuchFolder) {
		t.Fatalf("expected ErrNoSuchFolder, got %v", err)
	}
}

// A failing adb (device offline, no device, ...) must surface what adb said,
// not Client.Run's wrapper with the entire listing script in it.
func TestClientListDirReportsAdbsOwnErrorText(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	bin := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'error: device offline'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	_, err := New(bin).ListDir(context.Background(), "SERIAL1", "/sdcard")
	if err == nil || err.Error() != "error: device offline" {
		t.Fatalf("got %v, want exactly adb's own message", err)
	}
}
