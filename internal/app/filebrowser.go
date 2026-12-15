package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbles/filepicker"
	tea "github.com/charmbracelet/bubbletea"
)

// fileBrowser is the interactive local file/folder chooser behind action
// params of type "file" / "dir" (see actions.Param.Type) - the same bubbles
// filepicker the APK Info tool uses, wrapped with the handful of behaviors
// this app needs on top of it:
//
//   - files: enter opens a folder or picks a file (restricted to the
//     param's extensions, case-insensitively);
//   - folders: enter opens a folder, "s" picks the folder currently shown;
//   - both ("path" params): enter picks a file, "s" picks the folder;
//   - esc goes up one level and only cancels once back at the starting
//     folder (or the filesystem root), so backing out of a wrong subfolder
//     never throws the user out of the browser.
//
// Selection deliberately doesn't use filepicker's DidSelectFile: that
// re-reads the picker's *previous* directory listing right after enter has
// already navigated into a folder, which makes it report phantom selections
// (and, with DirAllowed, a spurious "wrong file type" for every folder
// opened - the bug APK Info's own picker still shows). picker.Path is only
// ever set for a file the user actually pressed enter on, so that is used
// instead.
type fileBrowser struct {
	picker filepicker.Model
	// allowFiles / allowDirs say what can be picked (at least one is set).
	allowFiles, allowDirs bool
	extensions            []string
	startDir              string

	// status is a transient message under the list (e.g. "Only .apk files
	// can be selected."), cleared by the next key press.
	status string
}

type fileBrowserEventKind int

const (
	browseNone fileBrowserEventKind = iota
	browsePicked
	browseCancelled
)

// fileBrowserEvent reports what a key press did to the browser beyond moving
// its cursor.
type fileBrowserEvent struct {
	kind fileBrowserEventKind
	path string // set for browsePicked
}

// browseChromeRows is how many of the right pane's rows the browser view
// (see viewParamFormBrowser) spends on everything but the list itself:
// action name, field label, current folder, and browseStatusRows of status.
const (
	browseStatusRows = 2
	browseChromeRows = 3 + browseStatusRows
)

// fileBrowserHeight budgets the picker's visible row count for a terminal of
// totalHeight rows: the browser lives in the dashboard's right pane, so it
// gets that pane's content height minus the browser's own chrome.
func fileBrowserHeight(totalHeight int) int {
	_, contentH := paneContentSize(0, bodyHeight(totalHeight))
	h := contentH - browseChromeRows
	if h < 3 {
		return 3
	}
	return h
}

// browseStartDir picks where a browser opens: in the currently chosen folder,
// or next to the currently chosen file, if that still exists; otherwise the
// user's home directory (falling back to the working directory), the same
// default the APK Info tool uses.
func browseStartDir(current string) string {
	if current != "" {
		if info, err := os.Stat(current); err == nil {
			if abs, err := filepath.Abs(current); err == nil {
				if info.IsDir() {
					return abs
				}
				return filepath.Dir(abs)
			}
		}
	}
	if d, err := os.UserHomeDir(); err == nil {
		return d
	}
	if d, err := os.Getwd(); err == nil {
		return d
	}
	return "."
}

func newFileBrowser(totalHeight int, startDir string, allowFiles, allowDirs bool, extensions []string) fileBrowser {
	extensions = cleanExtensions(extensions)
	fp := filepicker.New()
	fp.Styles = androidFilePickerStyles()
	fp.CurrentDirectory = startDir
	fp.FileAllowed = allowFiles
	// DirAllowed stays false: folders are always navigable regardless (the
	// picker opens them on enter), and enabling it only adds the stale
	// "selected a folder" reports described on fileBrowser.
	fp.DirAllowed = false
	// The browser is sized from the terminal height by the caller (and kept
	// in sync on resize), not by the picker's own AutoHeight.
	fp.AutoHeight = false
	// The browser lives in the right pane: drop the "-rw-r--r--" column to
	// leave the room to the file names.
	fp.ShowPermissions = false
	fp.SetHeight(fileBrowserHeight(totalHeight))

	switch {
	case !allowFiles:
		// Nothing but folders is selectable, so dim every file: no real file
		// name ends in "/", which makes the picker grey them all out.
		fp.AllowedTypes = []string{"/"}
	case len(extensions) > 0:
		// Display only (greys out non-matching files) - filepicker's own
		// suffix check is case-sensitive, so list both spellings; the actual
		// gate is hasAnyExtension below.
		for _, e := range extensions {
			fp.AllowedTypes = append(fp.AllowedTypes, strings.ToLower(e), strings.ToUpper(e))
		}
	}

	return fileBrowser{picker: fp, allowFiles: allowFiles, allowDirs: allowDirs, extensions: extensions, startDir: startDir}
}

// cleanExtensions makes ".apk" out of "apk" (a hand-written
// `extensions: [apk]` works too), lowercases, and drops blanks - so an
// accidental `[""]` means "no restriction" rather than "nothing matches".
func cleanExtensions(extensions []string) []string {
	var out []string
	for _, e := range extensions {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" {
			continue
		}
		if !strings.HasPrefix(e, ".") {
			e = "." + e
		}
		out = append(out, e)
	}
	return out
}

// hasAnyExtension reports whether name ends in one of extensions (as
// returned by cleanExtensions), ignoring case. An empty list accepts
// everything.
func hasAnyExtension(name string, extensions []string) bool {
	if len(extensions) == 0 {
		return true
	}
	lower := strings.ToLower(name)
	for _, e := range extensions {
		if strings.HasSuffix(lower, e) {
			return true
		}
	}
	return false
}

// atTop reports whether esc should cancel rather than go up: back at the
// folder the browser opened in, or nowhere left to go up to (the filesystem
// root - without this, a user who navigated above the start folder could
// never cancel).
func (b fileBrowser) atTop() bool {
	cur := b.picker.CurrentDirectory
	return cur == b.startDir || filepath.Dir(cur) == cur
}

// update feeds msg to the browser and reports a pick or a cancel, if that's
// what it was. Messages that aren't key presses (the async directory read,
// resizes) are forwarded untouched.
func (b fileBrowser) update(msg tea.Msg, t uiText) (fileBrowser, tea.Cmd, fileBrowserEvent) {
	if ws, ok := msg.(tea.WindowSizeMsg); ok {
		b.picker.SetHeight(fileBrowserHeight(ws.Height))
	}

	if k, ok := msg.(tea.KeyMsg); ok {
		b.status = ""
		switch k.String() {
		case "esc":
			if b.atTop() {
				return b, nil, fileBrowserEvent{kind: browseCancelled}
			}
			// Otherwise esc falls through to the picker's own Back binding
			// and goes up one level.
		case "s":
			if b.allowDirs {
				return b, nil, fileBrowserEvent{kind: browsePicked, path: b.picker.CurrentDirectory}
			}
		}
	}

	var cmd tea.Cmd
	b.picker, cmd = b.picker.Update(msg)

	if path := b.picker.Path; path != "" {
		// Consume it either way so a rejected file isn't re-reported (or
		// mistaken for a pick) on the next key press.
		b.picker.Path = ""
		if hasAnyExtension(path, b.extensions) {
			return b, cmd, fileBrowserEvent{kind: browsePicked, path: path}
		}
		b.status = fmt.Sprintf(t.BrowseWrongFileTypeFmt, strings.Join(b.extensions, ", "))
	}
	return b, cmd, fileBrowserEvent{}
}
