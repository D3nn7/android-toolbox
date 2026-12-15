package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/filepicker"
	tea "github.com/charmbracelet/bubbletea"
)

// packageLister lists the packages installed on the selected device
// (adb.Client.ListPackages, or a fake in tests).
type packageLister func(ctx context.Context, serial string, includeSystem bool) ([]string, error)

// listPackages is the lister package browsers use: the real adb client
// unless a test swapped in its own.
func (m Model) listPackages() packageLister {
	if m.packageLister != nil {
		return m.packageLister
	}
	client := m.adbClient
	return func(ctx context.Context, serial string, includeSystem bool) ([]string, error) {
		if client == nil {
			return nil, errors.New("adb is not available")
		}
		return client.ListPackages(ctx, serial, includeSystem)
	}
}

// packageListMsg is the result of one asynchronous package listing.
type packageListMsg struct {
	id            int64 // which browser asked (a closed browser's late answer is ignored)
	req           int   // which of that browser's requests this answers
	includeSystem bool
	pkgs          []string
	err           error
}

var packageBrowserSeq atomic.Int64

// packageBrowser is the picker behind a `type: package` param: the apps
// installed on the device, narrowed down by typing. Like deviceBrowser the
// listing comes through adb, so it is asynchronous; unlike it there is no
// folder tree, so every printable key goes to the filter and navigation uses
// the arrow keys only.
//
// By default only the apps the user installed are listed (that is what one
// wants to uninstall or reset); tab adds the system apps.
type packageBrowser struct {
	id     int64
	ctx    context.Context
	serial string
	list   packageLister
	styles filepicker.Styles

	includeSystem bool
	all           []string // the last listing that arrived
	loaded        bool     // all is meaningful (a listing has arrived)
	loading       bool
	req           int

	filter  string
	matches []string // all, narrowed by filter
	cursor  int
	offset  int
	height  int

	// focusName is the package to put the cursor on once the next listing (or
	// filter change) is applied - the app chosen before, when reopening.
	focusName string

	// status is a listing error, cleared by the next key press.
	status string
}

func newPackageBrowser(ctx context.Context, serial string, list packageLister, totalHeight int, current string) packageBrowser {
	return packageBrowser{
		id:        packageBrowserSeq.Add(1),
		ctx:       ctx,
		serial:    serial,
		list:      list,
		styles:    androidFilePickerStyles(),
		height:    fileBrowserHeight(totalHeight),
		focusName: current,
	}
}

// open (re)starts listing; the browser keeps showing what it has until the
// answer arrives.
func (b packageBrowser) open() (packageBrowser, tea.Cmd) {
	b.req++
	b.loading = true
	ctx, serial, list, id, req, sys := b.ctx, b.serial, b.list, b.id, b.req, b.includeSystem
	return b, func() tea.Msg {
		pkgs, err := list(ctx, serial, sys)
		return packageListMsg{id: id, req: req, includeSystem: sys, pkgs: pkgs, err: err}
	}
}

// current is the package under the cursor, or "" if nothing matches.
func (b packageBrowser) current() string {
	if b.cursor >= 0 && b.cursor < len(b.matches) {
		return b.matches[b.cursor]
	}
	return ""
}

// applyFilter recomputes matches: every whitespace-separated term of the
// filter must occur in the package name, ignoring case. The cursor goes to
// focusName if that is among the matches, otherwise to the top.
func (b packageBrowser) applyFilter() packageBrowser {
	terms := strings.Fields(strings.ToLower(b.filter))
	b.matches = b.matches[:0:0]
	for _, name := range b.all {
		lower := strings.ToLower(name)
		ok := true
		for _, t := range terms {
			if !strings.Contains(lower, t) {
				ok = false
				break
			}
		}
		if ok {
			b.matches = append(b.matches, name)
		}
	}
	b.cursor, b.offset = 0, 0
	for i, name := range b.matches {
		if name == b.focusName {
			b.cursor = i
		}
	}
	b.focusName = ""
	return b.scrollIntoView()
}

func (b packageBrowser) moveCursor(delta int) packageBrowser {
	b.cursor += delta
	if b.cursor >= len(b.matches) {
		b.cursor = len(b.matches) - 1
	}
	if b.cursor < 0 {
		b.cursor = 0
	}
	return b.scrollIntoView()
}

func (b packageBrowser) scrollIntoView() packageBrowser {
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
func (b packageBrowser) update(msg tea.Msg, t uiText) (packageBrowser, tea.Cmd, fileBrowserEvent) {
	none := fileBrowserEvent{}

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		b.height = fileBrowserHeight(msg.Height)
		return b.scrollIntoView(), nil, none

	case packageListMsg:
		if msg.id != b.id || msg.req != b.req {
			return b, nil, none
		}
		b.loading = false
		if msg.err != nil {
			b.all, b.loaded = nil, false
			b.matches = nil
			b.status = fmt.Sprintf(t.BrowsePackagesErrorFmt, msg.err.Error())
			return b, nil, none
		}
		b.all, b.loaded = msg.pkgs, true
		return b.applyFilter(), nil, none

	case tea.KeyMsg:
		b.status = ""
		switch msg.Type {
		case tea.KeyEsc:
			if b.filter != "" {
				b.filter = ""
				return b.applyFilter(), nil, none
			}
			return b, nil, fileBrowserEvent{kind: browseCancelled}
		case tea.KeyEnter:
			if name := b.current(); name != "" {
				return b, nil, fileBrowserEvent{kind: browsePicked, path: name}
			}
		case tea.KeyUp, tea.KeyCtrlP:
			return b.moveCursor(-1), nil, none
		case tea.KeyDown, tea.KeyCtrlN:
			return b.moveCursor(1), nil, none
		case tea.KeyPgUp:
			return b.moveCursor(-b.height), nil, none
		case tea.KeyPgDown:
			return b.moveCursor(b.height), nil, none
		case tea.KeyHome:
			return b.moveCursor(-len(b.matches)), nil, none
		case tea.KeyEnd:
			return b.moveCursor(len(b.matches)), nil, none
		case tea.KeyTab:
			// System apps in or out; keep the cursor on the same app if it
			// is still listed afterwards.
			b.includeSystem = !b.includeSystem
			b.focusName = b.current()
			nb, cmd := b.open()
			return nb, cmd, none
		case tea.KeyCtrlR:
			b.focusName = b.current()
			nb, cmd := b.open()
			return nb, cmd, none
		case tea.KeyCtrlU:
			b.filter = ""
			return b.applyFilter(), nil, none
		case tea.KeyBackspace:
			if b.filter != "" {
				_, size := utf8.DecodeLastRuneInString(b.filter)
				b.filter = b.filter[:len(b.filter)-size]
				return b.applyFilter(), nil, none
			}
		case tea.KeyRunes, tea.KeySpace:
			if !msg.Alt {
				b.filter += string(msg.Runes)
				return b.applyFilter(), nil, none
			}
		}
	}
	return b, nil, none
}

// view renders exactly b.height rows (blank-padded), so the screen around
// it - see viewParamFormBrowser's line budget - never changes size.
func (b packageBrowser) view(t uiText) string {
	rows := make([]string, 0, b.height)

	if b.loaded && len(b.matches) == 0 {
		msg := t.BrowseNoMatchingApps
		if len(b.all) == 0 {
			msg = t.BrowseNoApps
		}
		rows = append(rows, "  "+b.styles.DisabledFile.Render(msg))
	}
	for i := b.offset; i < len(b.matches) && len(rows) < b.height; i++ {
		if i == b.cursor {
			rows = append(rows, b.styles.Cursor.Render(">")+" "+b.styles.Selected.Render(b.matches[i]))
		} else {
			rows = append(rows, "  "+b.styles.File.Render(b.matches[i]))
		}
	}
	for len(rows) < b.height {
		rows = append(rows, "")
	}
	return strings.Join(rows, "\n")
}
