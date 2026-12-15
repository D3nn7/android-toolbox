package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"android-toolbox/internal/actions"
	"android-toolbox/internal/adb"
)

// fakeDevice is an in-memory Android filesystem behind the deviceLister
// seam: folders map to their entries; a folder with no entry is "no such
// folder", and errs injects any other failure for a folder.
type fakeDevice struct {
	tree  map[string][]adb.DirEntry
	errs  map[string]error
	calls []string
}

func (d *fakeDevice) list(_ context.Context, serial, dir string) ([]adb.DirEntry, error) {
	d.calls = append(d.calls, serial+" "+dir)
	if err, ok := d.errs[dir]; ok {
		return nil, err
	}
	entries, ok := d.tree[dir]
	if !ok {
		return nil, adb.ErrNoSuchFolder
	}
	return entries, nil
}

func dirE(name string) adb.DirEntry  { return adb.DirEntry{Name: name, IsDir: true} }
func fileE(name string) adb.DirEntry { return adb.DirEntry{Name: name} }

func newFakeDevice() *fakeDevice {
	return &fakeDevice{
		tree: map[string][]adb.DirEntry{
			"/":                    {dirE("sdcard"), dirE("system"), fileE("init.rc")},
			"/sdcard":              {dirE("DCIM"), dirE("Download"), fileE("notes.txt")},
			"/sdcard/Download":     {dirE("old"), fileE("app.apk"), fileE("Photo.JPG"), fileE("readme.txt")},
			"/sdcard/Download/old": {fileE("legacy.apk")},
			"/sdcard/DCIM":         {dirE("Camera")},
			"/sdcard/DCIM/Camera":  {},
			"/system":              {dirE("bin")},
		},
		errs: map[string]error{},
	}
}

// pullAction mirrors the built-in Pull File's device-side param (with
// confirm set so a finished form stops at the confirmation screen).
func pullAction() actions.Action {
	return actions.Action{
		ID: "pull", Name: "Pull File", Tool: actions.ToolADB, Command: `pull "{remote_path}" .`, Confirm: true,
		Params: []actions.Param{{Name: "remote_path", Label: "Path on the device", Type: actions.ParamPath,
			Location: actions.LocationDevice, Default: "/sdcard/Download/"}},
	}
}

func newDeviceTestModel(t *testing.T, dev *fakeDevice) Model {
	t.Helper()
	m := newParamFormTestModel(t)
	m.deviceLister = dev.list
	return m
}

// openDevice dispatches a and lets the first folder listing arrive.
func openDevice(t *testing.T, dev *fakeDevice, a actions.Action) Model {
	t.Helper()
	return dispatch(t, newDeviceTestModel(t, dev), a)
}

// pressAndSettle presses a key and delivers whatever listing it triggered.
func pressAndSettle(t *testing.T, m Model, key string) Model {
	t.Helper()
	var msg = keyEnter
	switch key {
	case "enter":
	case "esc":
		msg = keyEsc
	case "down":
		msg = keyDown
	default:
		msg = keyRune(rune(key[0]))
	}
	m, cmd := press(t, m, msg)
	return settle(t, m, cmd)
}

func TestDeviceBrowserOpensStraightAwayAtTheDefaultFolder(t *testing.T) {
	dev := newFakeDevice()
	m := newDeviceTestModel(t, dev)

	// Before the (asynchronous) listing arrives: browser is up and says so.
	updated, cmd := m.dispatchAction(pullAction())
	m = updated.(Model)
	if !m.paramForm.browsing || cmd == nil {
		t.Fatalf("expected the device browser to open and start listing, browsing=%v cmd=%v", m.paramForm.browsing, cmd != nil)
	}
	out := m.View()
	for _, want := range []string{m.text.BrowseDeviceFolderLabel + " /sdcard/Download", m.text.BrowseLoading} {
		if !strings.Contains(out, want) {
			t.Errorf("while loading, expected %q on screen, got:\n%s", want, out)
		}
	}

	m = settle(t, m, cmd)
	out = m.View()
	for _, want := range []string{"old/", "app.apk", "Photo.JPG", "readme.txt", m.text.BrowsePathFooter} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q on screen after loading, got:\n%s", want, out)
		}
	}
	if strings.Contains(out, m.text.BrowseLoading) {
		t.Error("the loading hint must go away once the listing arrived")
	}
	if got := dev.calls; len(got) != 1 || got[0] != "SERIAL1 /sdcard/Download" {
		t.Fatalf("expected one listing of /sdcard/Download on the selected device, got %v", got)
	}
}

func TestDeviceBrowserPicksAFileWithEnter(t *testing.T) {
	dev := newFakeDevice()
	m := openDevice(t, dev, pullAction())

	m = pressAndSettle(t, m, "down") // old/ -> app.apk
	m, _ = press(t, m, keyEnter)

	if m.current != screenConfirm {
		t.Fatalf("expected picking the only field's path to move on, current=%v browsing=%v", m.current, m.paramForm.browsing)
	}
	if got := m.confirm.params["remote_path"]; got != "/sdcard/Download/app.apk" {
		t.Fatalf("got %q, want /sdcard/Download/app.apk", got)
	}
}

func TestDeviceBrowserEnterOpensFoldersAndSTakesTheShownOne(t *testing.T) {
	dev := newFakeDevice()
	m := openDevice(t, dev, pullAction())

	// enter on old/ descends - it must not pick it.
	m = pressAndSettle(t, m, "enter")
	if !m.paramForm.browsing || m.paramForm.devBrowser.cwd != "/sdcard/Download/old" {
		t.Fatalf("expected to be inside old/, browsing=%v cwd=%q", m.paramForm.browsing, m.paramForm.devBrowser.cwd)
	}

	// A path param also takes the folder itself, with s - e.g. to pull a
	// whole folder.
	m, _ = press(t, m, keyRune('s'))
	if got := m.confirm.params["remote_path"]; got != "/sdcard/Download/old" {
		t.Fatalf("got %q, want the folder shown, /sdcard/Download/old", got)
	}
}

func TestDeviceBrowserFolderParamIgnoresFilesAndPicksWithS(t *testing.T) {
	dev := newFakeDevice()
	a := actions.Action{
		ID: "push", Name: "Push", Tool: actions.ToolADB, Command: `push x "{remote_path}"`, Confirm: true,
		Params: []actions.Param{{Name: "remote_path", Label: "Destination", Type: actions.ParamDir,
			Location: actions.LocationDevice, Default: "/sdcard/Download/"}},
	}
	m := openDevice(t, dev, a)
	if m.paramForm.browsing {
		t.Fatal("a folder default is taken as pre-selected, so no browser opens by itself")
	}
	if got := m.paramForm.picked[0]; got != "/sdcard/Download" {
		t.Fatalf("expected the default folder pre-selected (without trailing slash), got %q", got)
	}

	m = pressAndSettle(t, m, "enter") // enter on the field opens the browser inside the chosen folder
	if !m.paramForm.browsing || m.paramForm.devBrowser.cwd != "/sdcard/Download" {
		t.Fatalf("expected the browser to open inside the chosen folder, browsing=%v cwd=%q", m.paramForm.browsing, m.paramForm.devBrowser.cwd)
	}

	m = pressAndSettle(t, m, "down") // old/ -> app.apk
	m, _ = press(t, m, keyEnter)     // a file in a folders-only browser: nothing
	if !m.paramForm.browsing {
		t.Fatal("enter on a file must not pick anything in a folder browser")
	}

	m, _ = press(t, m, keyRune('s'))
	if got := m.confirm.params["remote_path"]; got != "/sdcard/Download" {
		t.Fatalf("got %q, want /sdcard/Download", got)
	}
}

func TestDeviceBrowserFileParamRejectsWrongExtensionCaseInsensitively(t *testing.T) {
	dev := newFakeDevice()
	a := actions.Action{
		ID: "pull", Name: "Pull", Tool: actions.ToolADB, Command: `pull "{p}"`, Confirm: true,
		Params: []actions.Param{{Name: "p", Label: "Photo", Type: actions.ParamFile,
			Location: actions.LocationDevice, Default: "/sdcard/Download/", Extensions: []string{".jpg"}}},
	}
	m := openDevice(t, dev, a)

	m = pressAndSettle(t, m, "down") // old/ -> app.apk: not a .jpg
	m, _ = press(t, m, keyEnter)
	if !m.paramForm.browsing || !strings.Contains(m.paramForm.devBrowser.status, ".jpg") {
		t.Fatalf("expected a rejection naming the allowed type, status=%q", m.paramForm.devBrowser.status)
	}
	if !strings.Contains(m.View(), m.paramForm.devBrowser.status) {
		t.Fatal("expected the rejection to be visible")
	}

	m = pressAndSettle(t, m, "down") // -> Photo.JPG (upper-case extension)
	if m.paramForm.devBrowser.status != "" {
		t.Fatalf("expected the next key to clear the hint, got %q", m.paramForm.devBrowser.status)
	}
	m, _ = press(t, m, keyEnter)
	if got := m.confirm.params["p"]; got != "/sdcard/Download/Photo.JPG" {
		t.Fatalf("got %q, want /sdcard/Download/Photo.JPG", got)
	}
}

func TestDeviceBrowserEscGoesUpAndOnlyCancelsAtTheStart(t *testing.T) {
	dev := newFakeDevice()
	m := openDevice(t, dev, pullAction())

	m = pressAndSettle(t, m, "enter") // into old/
	m = pressAndSettle(t, m, "esc")   // back up - not out
	if !m.paramForm.browsing || m.paramForm.devBrowser.cwd != "/sdcard/Download" {
		t.Fatalf("esc inside a subfolder must go up, browsing=%v cwd=%q", m.paramForm.browsing, m.paramForm.devBrowser.cwd)
	}
	if got := m.paramForm.devBrowser.entries[m.paramForm.devBrowser.cursor].Name; got != "old" {
		t.Fatalf("expected the cursor back on the folder we came from, on %q", got)
	}

	m, _ = press(t, m, keyEsc) // at the start folder: cancel
	if m.paramForm.browsing || m.current != screenParamForm {
		t.Fatalf("esc at the start folder must return to the form, browsing=%v current=%v", m.paramForm.browsing, m.current)
	}
	if m.paramForm.picked[0] != "" {
		t.Fatalf("cancelling must not choose anything, got %q", m.paramForm.picked[0])
	}
}

func TestDeviceBrowserCanGoAboveTheStartAndStillCancelAtTheRoot(t *testing.T) {
	dev := newFakeDevice()
	m := openDevice(t, dev, pullAction())

	m = pressAndSettle(t, m, "h") // up from the start folder: allowed
	m = pressAndSettle(t, m, "h")
	if got := m.paramForm.devBrowser.cwd; got != "/" {
		t.Fatalf("expected to reach the root, at %q", got)
	}
	m = pressAndSettle(t, m, "h") // nowhere further up
	if got := m.paramForm.devBrowser.cwd; got != "/" {
		t.Fatalf("expected to stay at the root, at %q", got)
	}
	m, _ = press(t, m, keyEsc)
	if m.paramForm.browsing {
		t.Fatal("esc at the root must cancel - there is no further up to go")
	}
}

func TestDeviceBrowserFallsBackWhenTheDefaultFolderDoesNotExist(t *testing.T) {
	dev := newFakeDevice()
	delete(dev.tree, "/sdcard/Download")
	m := openDevice(t, dev, pullAction())

	if got := m.paramForm.devBrowser.cwd; got != "/sdcard" {
		t.Fatalf("expected a missing default folder to fall back to its parent /sdcard, at %q", got)
	}
	if m.paramForm.devBrowser.status != "" {
		t.Fatalf("a successful fallback is no error, got %q", m.paramForm.devBrowser.status)
	}
	// Esc must now cancel right here, not keep climbing past where we landed.
	m, _ = press(t, m, keyEsc)
	if m.paramForm.browsing {
		t.Fatal("esc at the fallback folder (the effective start) must cancel")
	}
}

func TestDeviceBrowserReportsAnUnreadableFolderAndStaysUsable(t *testing.T) {
	dev := newFakeDevice()
	dev.errs["/sdcard/Download/old"] = adb.ErrPermissionDenied
	m := openDevice(t, dev, pullAction())

	m = pressAndSettle(t, m, "enter") // try to open old/
	b := m.paramForm.devBrowser
	if b.cwd != "/sdcard/Download" {
		t.Fatalf("a failed folder must leave us where we were, at %q", b.cwd)
	}
	want := fmt.Sprintf(m.text.BrowseDeviceErrorFmt, "/sdcard/Download/old", "permission denied")
	if b.status != want || !strings.Contains(m.View(), want) {
		t.Fatalf("expected %q on screen, status=%q", want, b.status)
	}

	m = pressAndSettle(t, m, "down")
	if m.paramForm.devBrowser.status != "" {
		t.Fatal("expected the error to clear on the next key")
	}
	if got := m.paramForm.devBrowser.cursor; got != 1 {
		t.Fatalf("expected the browser to keep working, cursor=%d", got)
	}
}

func TestDeviceBrowserShowsAnAdbFailureWhenNothingCouldBeListed(t *testing.T) {
	dev := newFakeDevice()
	dev.errs["/sdcard/Download"] = fmt.Errorf("error: device offline")
	m := openDevice(t, dev, pullAction())

	if got := m.View(); !strings.Contains(got, "error: device offline") {
		t.Fatalf("expected the adb error on screen, got:\n%s", got)
	}
	m, _ = press(t, m, keyEsc) // and the user can always get out
	if m.paramForm.browsing {
		t.Fatal("esc must leave a browser that couldn't list anything")
	}
}

func TestDeviceBrowserIgnoresStaleAndForeignAnswers(t *testing.T) {
	dev := newFakeDevice()
	m := openDevice(t, dev, pullAction())
	b := m.paramForm.devBrowser

	stale := deviceDirMsg{id: b.id, req: b.req - 1, dir: "/system", entries: dev.tree["/system"]}
	foreign := deviceDirMsg{id: b.id + 99, req: b.req, dir: "/system", entries: dev.tree["/system"]}
	for _, msg := range []deviceDirMsg{stale, foreign} {
		updated, _ := m.Update(msg)
		if got := updated.(Model).paramForm.devBrowser.cwd; got != "/sdcard/Download" {
			t.Fatalf("an answer for another request/browser must be ignored, browser moved to %q", got)
		}
	}
}

func TestDeviceBrowserShowsEmptyFoldersAndKeepsItsHeight(t *testing.T) {
	dev := newFakeDevice()
	m := openDevice(t, dev, pullAction())
	m = pressAndSettle(t, m, "h")     // /sdcard, cursor on the Download we came from
	m = pressAndSettle(t, m, "k")     // DCIM
	m = pressAndSettle(t, m, "enter") // DCIM
	m = pressAndSettle(t, m, "enter") // Camera: empty

	if m.paramForm.devBrowser.cwd != "/sdcard/DCIM/Camera" {
		t.Fatalf("at %q", m.paramForm.devBrowser.cwd)
	}
	if !strings.Contains(m.View(), m.text.BrowseEmptyFolder) {
		t.Fatalf("expected an empty folder to say so, got:\n%s", m.View())
	}
	// Empty or not, the list is always exactly b.height rows.
	if got := strings.Count(m.paramForm.devBrowser.view(m.text), "\n") + 1; got != m.paramForm.devBrowser.height {
		t.Fatalf("list is %d rows, want %d", got, m.paramForm.devBrowser.height)
	}
}

func TestDeviceBrowserScrollsLongFoldersAndFitsTheTerminal(t *testing.T) {
	dev := newFakeDevice()
	var many []adb.DirEntry
	for i := 0; i < 80; i++ {
		many = append(many, fileE(fmt.Sprintf("file-%02d.txt", i)))
	}
	dev.tree["/sdcard/Download"] = many

	for _, h := range []int{20, 24, 40} {
		m := newDeviceTestModel(t, dev)
		m.height = h
		m = dispatch(t, m, pullAction())

		// Walk to the bottom: the cursor row must always stay visible.
		m = pressAndSettle(t, m, "G")
		out := m.viewParamFormBrowser()
		if !strings.Contains(out, "file-79.txt") {
			t.Errorf("height %d: expected the last entry to be scrolled into view, got:\n%s", h, out)
		}
		if strings.Contains(out, "file-00.txt") && h < 80 {
			t.Errorf("height %d: expected the top of the list to have scrolled off", h)
		}
		_, paneH := paneContentSize(0, bodyHeight(h))
		if got := lipgloss.Height(out); got > paneH {
			t.Errorf("height %d: device browser content is %d rows, its pane has %d\n%s", h, got, paneH, out)
		}
		if got := lipgloss.Height(m.View()); got > h-1 {
			t.Errorf("height %d: screen is %d lines, must fit in %d", h, got, h-1)
		}
		if !strings.Contains(m.View(), m.text.BrowsePathFooter) {
			t.Errorf("height %d: the footer must stay visible", h)
		}

		m = pressAndSettle(t, m, "g")
		if !strings.Contains(m.viewParamFormBrowser(), "file-00.txt") {
			t.Errorf("height %d: expected g to jump back to the top", h)
		}
	}
}

func TestDeviceBrowserFollowsTerminalResize(t *testing.T) {
	dev := newFakeDevice()
	m := openDevice(t, dev, pullAction())
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 50})
	if got, want := updated.(Model).paramForm.devBrowser.height, fileBrowserHeight(50); got != want {
		t.Fatalf("expected the open browser to resize to %d rows, got %d", want, got)
	}
}

func TestDeviceStartDir(t *testing.T) {
	for _, tc := range []struct {
		name, current, def string
		allowFiles         bool
		wantDir, wantFocus string
	}{
		{"nothing chosen, folder default", "", "/sdcard/Download/", true, "/sdcard/Download", ""},
		{"nothing chosen, file default", "", "/sdcard/a.txt", true, "/sdcard", "a.txt"},
		{"nothing chosen, dir param", "", "/sdcard/Download/", false, "/sdcard/Download", ""},
		{"no usable default", "", "", true, "/sdcard", ""},
		{"relative default", "", "Download", true, "/sdcard", ""},
		{"chosen file: next to it", "/sdcard/Download/app.apk", "/x/", true, "/sdcard/Download", "app.apk"},
		{"chosen folder of a dir param: inside it", "/sdcard/Download", "/x/", false, "/sdcard/Download", ""},
		{"root", "/", "", false, "/", ""},
	} {
		dir, focus := deviceStartDir(tc.current, tc.def, tc.allowFiles)
		if dir != tc.wantDir || focus != tc.wantFocus {
			t.Errorf("%s: deviceStartDir = (%q, %q), want (%q, %q)", tc.name, dir, focus, tc.wantDir, tc.wantFocus)
		}
	}
}

func TestInitialPickedValueOnTheDevice(t *testing.T) {
	dev := actions.LocationDevice
	for _, tc := range []struct {
		name string
		p    actions.Param
		want string
	}{
		{"folder param takes an absolute default", actions.Param{Type: actions.ParamDir, Location: dev, Default: "/sdcard/Download/"}, "/sdcard/Download"},
		{"file param takes a file default", actions.Param{Type: actions.ParamFile, Location: dev, Default: "/sdcard/a.txt"}, "/sdcard/a.txt"},
		{"a trailing slash only says where to open", actions.Param{Type: actions.ParamPath, Location: dev, Default: "/sdcard/Download/"}, ""},
		{"relative default is no device path", actions.Param{Type: actions.ParamDir, Location: dev, Default: "Download"}, ""},
		{"no default", actions.Param{Type: actions.ParamDir, Location: dev}, ""},
	} {
		if got := initialPickedValue(tc.p); got != tc.want {
			t.Errorf("%s: initialPickedValue = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestParamFormCannotRunWithAnEmptyDevicePath(t *testing.T) {
	dev := newFakeDevice()
	m := openDevice(t, dev, pullAction())
	m, _ = press(t, m, keyEsc) // leave the automatic browser without choosing

	m, _ = press(t, m, keyEnter) // enter on the field re-opens the browser...
	if !m.paramForm.browsing {
		t.Fatal("enter on an empty device field must open its browser")
	}
	m, _ = press(t, m, keyEsc)
	m.paramForm.status = ""
	if len(m.paramForm.action.Params) == 1 && m.paramForm.firstUnpicked() != 0 {
		t.Fatal("an unchosen device path must count as unpicked")
	}
	if got, _ := m.submitParamForm(); got.(Model).current != screenParamForm {
		t.Fatal("running with no device path chosen must be blocked")
	} else if s := got.(Model).paramForm.status; s != m.text.ParamPickPathFirst {
		t.Fatalf("expected the 'file or folder first' hint, got %q", s)
	}
}

// A PC path param ("path": file or folder) - the local browser's counterpart.
func TestLocalPathParamPicksFilesWithEnterAndFoldersWithS(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	if err := os.Mkdir(filepath.Join(home, "album"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, "album", "pic.jpg"))
	writeFile(t, filepath.Join(home, "z-notes.txt"))

	a := actions.Action{
		ID: "push", Name: "Push", Tool: actions.ToolADB, Command: `push "{p}" /sdcard/`, Confirm: true,
		Params: []actions.Param{{Name: "p", Label: "File or folder on this PC", Type: actions.ParamPath}},
	}

	// A file: enter.
	m := dispatch(t, newParamFormTestModel(t), a)
	if b := m.paramForm.browser; !b.allowFiles || !b.allowDirs {
		t.Fatalf("a path param must allow files and folders, got files=%v dirs=%v", b.allowFiles, b.allowDirs)
	}
	if !strings.Contains(m.View(), m.text.BrowsePathFooter) {
		t.Fatalf("expected the file-or-folder legend, got:\n%s", m.View())
	}
	m = pressAndSettle(t, m, "down") // album -> z-notes.txt
	m, _ = press(t, m, keyEnter)
	if got := m.confirm.params["p"]; got != filepath.Join(home, "z-notes.txt") {
		t.Fatalf("got %q", got)
	}

	// A folder: enter descends (and doesn't pick), s takes the one shown.
	m = dispatch(t, newParamFormTestModel(t), a)
	m = pressAndSettle(t, m, "enter") // into album
	if !m.paramForm.browsing {
		t.Fatal("enter on a folder must only open it")
	}
	m, _ = press(t, m, keyRune('s'))
	if got := m.confirm.params["p"]; got != filepath.Join(home, "album") {
		t.Fatalf("got %q", got)
	}
}

func TestLocalPathParamIgnoresAFolderDefault(t *testing.T) {
	// An old actions.yaml still has `default: "."` on Push File's source; a
	// path param must not silently treat that as "push the working folder".
	dir := t.TempDir()
	if got := initialPickedValue(actions.Param{Type: actions.ParamPath, Default: dir}); got != "" {
		t.Fatalf("a folder default must not pre-select anything for a path param, got %q", got)
	}
	if got := initialPickedValue(actions.Param{Type: actions.ParamPath, Default: "."}); got != "" {
		t.Fatalf("'.' must not pre-select anything for a path param, got %q", got)
	}
}

// "s" takes the folder shown - which a file-only param must never accept.
func TestSDoesNotPickAFolderForAFileOnlyParam(t *testing.T) {
	dev := newFakeDevice()
	onDevice := actions.Action{
		ID: "pull", Name: "Pull", Tool: actions.ToolADB, Command: `pull "{p}"`, Confirm: true,
		Params: []actions.Param{{Name: "p", Label: "File", Type: actions.ParamFile, Location: actions.LocationDevice, Default: "/sdcard/Download/"}},
	}
	m := openDevice(t, dev, onDevice)
	m, _ = press(t, m, keyRune('s'))
	if !m.paramForm.browsing || m.paramForm.picked[0] != "" {
		t.Fatalf("s must not pick a folder for a file param on the device, browsing=%v picked=%q", m.paramForm.browsing, m.paramForm.picked[0])
	}

	home := t.TempDir()
	setHome(t, home)
	onPC := onDevice
	onPC.Params = []actions.Param{{Name: "p", Label: "File", Type: actions.ParamFile}}
	m = dispatch(t, newParamFormTestModel(t), onPC)
	m, _ = press(t, m, keyRune('s'))
	if !m.paramForm.browsing || m.paramForm.picked[0] != "" {
		t.Fatalf("s must not pick a folder for a file param on the PC, browsing=%v picked=%q", m.paramForm.browsing, m.paramForm.picked[0])
	}
}

// Device file names can be arbitrarily long too; a row wider than the pane
// would wrap and push the list taller than its budget.
func TestDeviceBrowserCutsLongNamesToThePaneWidth(t *testing.T) {
	dev := newFakeDevice()
	dev.tree["/sdcard/Download"] = []adb.DirEntry{
		fileE("0-" + strings.Repeat("very-long-file-name-", 12) + ".txt"),
		fileE("short.txt"),
	}
	m := newDeviceTestModel(t, dev)
	m = dispatch(t, m, pullAction())

	view := m.viewParamFormBrowser()
	if !strings.Contains(view, "short.txt") {
		t.Fatalf("expected the listing, got:\n%s", view)
	}
	for _, l := range strings.Split(view, "\n") {
		if w := lipgloss.Width(l); w > m.rightPaneContentWidth() {
			t.Errorf("row is %d cells wide, the pane has %d: %q", w, m.rightPaneContentWidth(), l)
		}
	}
}
