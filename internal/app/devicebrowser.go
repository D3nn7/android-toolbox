package app

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync/atomic"

	"github.com/charmbracelet/bubbles/filepicker"
	tea "github.com/charmbracelet/bubbletea"

	"android-toolbox/internal/adb"
)

// deviceLister lists one folder on the selected device (adb.Client.ListDir,
// or a fake in tests).
type deviceLister func(ctx context.Context, serial, dir string) ([]adb.DirEntry, error)

// listDeviceDir is the lister device browsers use: the real adb client unless
// a test swapped in its own.
func (m Model) listDeviceDir() deviceLister {
	if m.deviceLister != nil {
		return m.deviceLister
	}
	client := m.adbClient
	return func(ctx context.Context, serial, dir string) ([]adb.DirEntry, error) {
		if client == nil {
			return nil, errors.New("adb is not available")
		}
		return client.ListDir(ctx, serial, dir)
	}
}

// deviceDirMsg is the result of one asynchronous folder listing.
type deviceDirMsg struct {
	id      int64 // which browser asked (a closed browser's late answer is ignored)
	req     int   // which of that browser's requests this answers
	dir     string
	entries []adb.DirEntry
	err     error
}

var deviceBrowserSeq atomic.Int64

// deviceBrowser is fileBrowser's counterpart for the Android device: the same
// keys and the same pick rules, but over a folder listing fetched through adb
// (so it's asynchronous, and the filepicker - which only reads the local
// filesystem - can't be used). Device paths are always POSIX, so this uses
// package path, never path/filepath (which would use backslashes on Windows).
type deviceBrowser struct {
	id     int64
	ctx    context.Context
	serial string
	list   deviceLister
	styles filepicker.Styles

	allowFiles, allowDirs bool
	extensions            []string

	// startDir is where esc stops going up and cancels instead (like
	// fileBrowser). cwd is the folder shown ("" until the first listing
	// arrives).
	startDir string
	cwd      string
	entries  []adb.DirEntry

	cursor, offset, height int

	// req counts requests; only the answer to the latest one is used, so
	// quickly descending and going back up can't show a stale folder.
	req     int
	loading bool
	// focusName is the entry to put the cursor on once the pending listing
	// arrives (the folder we just came up from).
	focusName string

	// status is a transient warning under the list (an unreadable folder, a
	// wrong file type), cleared by the next key press.
	status string
}

func newDeviceBrowser(ctx context.Context, serial string, list deviceLister, totalHeight int, startDir string, allowFiles, allowDirs bool, extensions []string) deviceBrowser {
	return deviceBrowser{
		id:         deviceBrowserSeq.Add(1),
		ctx:        ctx,
		serial:     serial,
		list:       list,
		styles:     androidFilePickerStyles(),
		allowFiles: allowFiles,
		allowDirs:  allowDirs,
		extensions: cleanExtensions(extensions),
		startDir:   startDir,
		height:     fileBrowserHeight(totalHeight),
	}
}

// deviceStartDir picks where a device browser opens, and which entry to put
// the cursor on: inside the currently chosen folder, or next to the chosen
// file/folder; with nothing chosen, the param's default if that's a device
// path, else the shared storage.
func deviceStartDir(current, def string, allowFiles bool) (dir, focus string) {
	switch {
	case strings.HasPrefix(current, "/"):
		if !allowFiles {
			return path.Clean(current), ""
		}
		return path.Dir(current), path.Base(current)
	case strings.HasPrefix(def, "/"):
		if !allowFiles || strings.HasSuffix(def, "/") {
			return path.Clean(def), ""
		}
		return path.Dir(def), path.Base(def)
	}
	return "/sdcard", ""
}

// open starts listing dir; the browser keeps showing what it has until the
// answer arrives. focus names the entry to put the cursor on afterwards.
func (b deviceBrowser) open(dir, focus string) (deviceBrowser, tea.Cmd) {
	b.req++
	b.loading = true
	b.focusName = focus
	ctx, serial, list, id, req := b.ctx, b.serial, b.list, b.id, b.req
	return b, func() tea.Msg {
		entries, err := list(ctx, serial, dir)
		return deviceDirMsg{id: id, req: req, dir: dir, entries: entries, err: err}
	}
}

// atTop reports whether esc should cancel rather than go up.
func (b deviceBrowser) atTop() bool {
	return b.cwd == "" || b.cwd == b.startDir || b.cwd == "/"
}

func (b deviceBrowser) selectable(e adb.DirEntry) bool {
	if e.IsDir {
		return true
	}
	return b.allowFiles && hasAnyExtension(e.Name, b.extensions)
}

// moveCursor moves the cursor by delta (clamped) and scrolls it into view.
func (b deviceBrowser) moveCursor(delta int) deviceBrowser {
	b.cursor += delta
	if b.cursor >= len(b.entries) {
		b.cursor = len(b.entries) - 1
	}
	if b.cursor < 0 {
		b.cursor = 0
	}
	return b.scrollIntoView()
}

func (b deviceBrowser) scrollIntoView() deviceBrowser {
	h := b.height
	if h < 1 {
		h = 1
	}
	if b.cursor < b.offset {
		b.offset = b.cursor
	}
	if b.cursor >= b.offset+h {
		b.offset = b.cursor - h + 1
	}
	if b.offset < 0 {
		b.offset = 0
	}
	return b
}

// update feeds msg to the browser and reports a pick or a cancel, like
// fileBrowser.update.
func (b deviceBrowser) update(msg tea.Msg, t uiText) (deviceBrowser, tea.Cmd, fileBrowserEvent) {
	none := fileBrowserEvent{}

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		b.height = fileBrowserHeight(msg.Height)
		return b.scrollIntoView(), nil, none

	case deviceDirMsg:
		if msg.id != b.id || msg.req != b.req {
			return b, nil, none
		}
		b.loading = false
		if msg.err != nil {
			// The very first listing failing because the folder doesn't exist
			// (a default like /sdcard/Download/ some devices don't have): fall
			// back toward the root instead of showing nothing at all.
			if b.cwd == "" && errors.Is(msg.err, adb.ErrNoSuchFolder) && msg.dir != "/" {
				parent := path.Dir(msg.dir)
				b.startDir = parent
				nb, cmd := b.open(parent, "")
				return nb, cmd, none
			}
			b.status = fmt.Sprintf(t.BrowseDeviceErrorFmt, msg.dir, msg.err.Error())
			return b, nil, none
		}
		b.cwd, b.entries = msg.dir, msg.entries
		b.cursor, b.offset = 0, 0
		for i, e := range b.entries {
			if e.Name == b.focusName {
				b.cursor = i
			}
		}
		b.focusName = ""
		return b.scrollIntoView(), nil, none

	case tea.KeyMsg:
		b.status = ""
		var cur *adb.DirEntry
		if b.cursor >= 0 && b.cursor < len(b.entries) {
			cur = &b.entries[b.cursor]
		}

		up := func() (deviceBrowser, tea.Cmd, fileBrowserEvent) {
			if b.cwd == "" || b.cwd == "/" {
				return b, nil, none
			}
			nb, cmd := b.open(path.Dir(b.cwd), path.Base(b.cwd))
			return nb, cmd, none
		}
		descend := func() (deviceBrowser, tea.Cmd, fileBrowserEvent) {
			nb, cmd := b.open(path.Join(b.cwd, cur.Name), "")
			return nb, cmd, none
		}

		switch msg.String() {
		case "esc":
			if b.atTop() {
				return b, nil, fileBrowserEvent{kind: browseCancelled}
			}
			return up()
		case "h", "left", "backspace":
			return up()
		case "up", "k", "ctrl+p":
			return b.moveCursor(-1), nil, none
		case "down", "j", "ctrl+n":
			return b.moveCursor(1), nil, none
		case "pgup", "K":
			return b.moveCursor(-b.height), nil, none
		case "pgdown", "J":
			return b.moveCursor(b.height), nil, none
		case "g":
			return b.moveCursor(-len(b.entries)), nil, none
		case "G":
			return b.moveCursor(len(b.entries)), nil, none
		case "l", "right":
			if cur != nil && cur.IsDir {
				return descend()
			}
		case "enter":
			switch {
			case cur == nil:
			case cur.IsDir:
				return descend()
			case b.allowFiles && hasAnyExtension(cur.Name, b.extensions):
				return b, nil, fileBrowserEvent{kind: browsePicked, path: path.Join(b.cwd, cur.Name)}
			case b.allowFiles:
				b.status = fmt.Sprintf(t.BrowseWrongFileTypeFmt, strings.Join(b.extensions, ", "))
			}
		case "s":
			if b.allowDirs && b.cwd != "" {
				return b, nil, fileBrowserEvent{kind: browsePicked, path: b.cwd}
			}
		}
	}
	return b, nil, none
}

// view renders exactly b.height rows (blank-padded), so the screen around
// it - see viewParamFormBrowser's line budget - never changes size.
func (b deviceBrowser) view(t uiText) string {
	rows := make([]string, 0, b.height)

	if len(b.entries) == 0 && b.cwd != "" && !b.loading {
		rows = append(rows, "  "+b.styles.DisabledFile.Render(t.BrowseEmptyFolder))
	}
	for i := b.offset; i < len(b.entries) && len(rows) < b.height; i++ {
		e := b.entries[i]
		name := e.Name
		if e.IsDir {
			name += "/"
		}
		selectable := b.selectable(e)

		var row string
		switch {
		case i == b.cursor && selectable:
			row = b.styles.Cursor.Render(">") + " " + b.styles.Selected.Render(name)
		case i == b.cursor:
			row = b.styles.Cursor.Render(">") + " " + b.styles.DisabledSelected.Render(name)
		case e.IsDir:
			row = "  " + b.styles.Directory.Render(name)
		case selectable:
			row = "  " + b.styles.File.Render(name)
		default:
			row = "  " + b.styles.DisabledFile.Render(name)
		}
		rows = append(rows, row)
	}
	for len(rows) < b.height {
		rows = append(rows, "")
	}
	return strings.Join(rows, "\n")
}
