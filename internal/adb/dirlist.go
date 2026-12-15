package adb

import (
	"context"
	"errors"
	"sort"
	"strings"
)

// The two ways listing a folder on the device can fail on its own terms
// (anything else - a dead adb connection, say - is reported verbatim).
var (
	ErrNoSuchFolder     = errors.New("no such folder")
	ErrPermissionDenied = errors.New("permission denied")
)

// DirEntry is one entry of a directory listing on the device.
type DirEntry struct {
	Name  string
	IsDir bool
}

// ListDir lists the (non-hidden) entries of dir on the device: folders
// first, then files, each group sorted case-insensitively.
//
// It runs a small shell snippet instead of parsing `ls`: the output format of
// `ls` (flags, columns, date format, how symlinks are shown) varies a lot
// between Android versions, whereas the snippet only uses shell builtins and
// prints one controlled line per entry (see dirListScript). It also means a
// symlink to a folder - /sdcard itself is one on most devices - is
// reported as a folder, which `ls -p` would not.
func (c *Client) ListDir(ctx context.Context, serial, dir string) ([]DirEntry, error) {
	out, err := c.Shell(ctx, serial, dirListScript(dir))
	if err != nil {
		// Client.Run's error embeds the whole command line - here, the
		// listing script - which is noise to a user. What adb itself said
		// ("error: device offline") is the useful part.
		if msg := strings.Join(strings.Fields(out), " "); msg != "" {
			return nil, errors.New(msg)
		}
		return nil, err
	}
	return parseDirListing(out)
}

// shellQuote wraps s in single quotes for a POSIX shell, so spaces, `$`, `"`
// and everything else in a path reach the command literally.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// dirListScript is the one-line device shell command behind ListDir. Output,
// one line each:
//
//	d <name>   a folder (or a symlink to one)
//	f <name>   anything else
//	E denied   the folder can't be read (the only line then)
//	E missing  the folder doesn't exist (the only line then)
//
// Hidden entries (leading dot) are not listed, like the local file browser.
func dirListScript(dir string) string {
	q := shellQuote(dir)
	return "cd " + q + " 2>/dev/null || { [ -e " + q + " ] && echo 'E denied' || echo 'E missing'; exit 0; }; " +
		"[ -r . ] || { echo 'E denied'; exit 0; }; " +
		`for f in *; do [ -e "$f" ] || [ -L "$f" ] || continue; if [ -d "$f" ]; then echo "d $f"; else echo "f $f"; fi; done`
}

// parseDirListing turns dirListScript's output into sorted entries. Lines it
// doesn't recognize (adb noise, stderr merged into the output) are ignored; if
// that leaves nothing but unrecognized text - e.g. "error: device offline" -
// that text is the error, rather than reporting an empty folder.
func parseDirListing(out string) ([]DirEntry, error) {
	var entries []DirEntry
	var unrecognized []string
	for _, line := range strings.Split(out, "\n") {
		// adb on older devices turns the shell's \n into \r\n.
		line = strings.TrimRight(line, "\r")
		switch {
		case line == "E denied":
			return nil, ErrPermissionDenied
		case line == "E missing":
			return nil, ErrNoSuchFolder
		case strings.HasPrefix(line, "d ") && len(line) > 2:
			entries = append(entries, DirEntry{Name: line[2:], IsDir: true})
		case strings.HasPrefix(line, "f ") && len(line) > 2:
			entries = append(entries, DirEntry{Name: line[2:]})
		case strings.TrimSpace(line) != "":
			unrecognized = append(unrecognized, strings.TrimSpace(line))
		}
	}
	if len(entries) == 0 && len(unrecognized) > 0 {
		return nil, errors.New(strings.Join(unrecognized, " "))
	}

	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		a, b := strings.ToLower(entries[i].Name), strings.ToLower(entries[j].Name)
		if a != b {
			return a < b
		}
		return entries[i].Name < entries[j].Name
	})
	return entries, nil
}
