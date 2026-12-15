package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"android-toolbox/internal/actions"
	"android-toolbox/internal/config"
)

func newParamFormTestModel(t *testing.T) Model {
	t.Helper()
	m := New(context.Background(), config.Paths{}, config.Settings{}, config.State{}, nil)
	m.width, m.height = 120, 32
	m.dashboard.serial = "SERIAL1"
	return m
}

// setHome points os.UserHomeDir at dir (where file browsers open when
// nothing is chosen yet) for the duration of the test.
func setHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

// settle runs cmd (a browser's directory read) and feeds its result back
// through the root Update, the way the Bubbletea runtime would. A device
// browser may answer by asking for a further listing (falling back to a
// parent folder); that follow-up is run too. Other commands (cursor blinks,
// ticks) are deliberately not followed - they'd sleep.
func settle(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for i := 0; cmd != nil && i < 20; i++ {
		msg := cmd()
		if msg == nil {
			return m
		}
		var updated tea.Model
		updated, cmd = m.Update(msg)
		m = updated.(Model)
		if _, ok := msg.(deviceDirMsg); !ok {
			return m
		}
	}
	return m
}

func press(t *testing.T, m Model, key tea.KeyMsg) (Model, tea.Cmd) {
	t.Helper()
	updated, cmd := m.Update(key)
	return updated.(Model), cmd
}

var (
	keyEnter = tea.KeyMsg{Type: tea.KeyEnter}
	keyEsc   = tea.KeyMsg{Type: tea.KeyEsc}
	keyDown  = tea.KeyMsg{Type: tea.KeyDown}
	keyTab   = tea.KeyMsg{Type: tea.KeyTab}
)

func keyRune(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }

// dispatch opens a as if it had just been run from the action list.
func dispatch(t *testing.T, m Model, a actions.Action) Model {
	t.Helper()
	updated, cmd := m.dispatchAction(a)
	return settle(t, updated.(Model), cmd)
}

// installAction mirrors the built-in Install APK entry, but with confirm set
// so a finished form stops at the confirmation screen (which exposes the
// values it was about to run with) instead of starting adb.
func installAction() actions.Action {
	return actions.Action{
		ID: "install", Name: "Install APK", Tool: actions.ToolADB, Command: `install -r "{apk_path}"`, Confirm: true,
		Params: []actions.Param{{Name: "apk_path", Label: "Path to the APK file", Type: actions.ParamFile, Extensions: []string{".apk"}}},
	}
}

func writeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParamFormOpensBrowserStraightAwayForALeadingFileParam(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	m := dispatch(t, newParamFormTestModel(t), installAction())

	if m.current != screenParamForm || !m.paramForm.browsing {
		t.Fatalf("expected Install APK to land in the file browser, current=%v browsing=%v", m.current, m.paramForm.browsing)
	}
	if m.paramForm.browser.allowDirs || !m.paramForm.browser.allowFiles {
		t.Fatal("an apk_path param must open a file browser, not a folder browser")
	}
	if got := m.paramForm.browser.picker.CurrentDirectory; got != home {
		t.Fatalf("expected the browser to open in the home directory %q, got %q", home, got)
	}
	// Wide enough that no temp-dir path (macOS's are very long) gets
	// shortened - shortening has its own test below.
	m.width = 500
	out := m.View()
	for _, want := range []string{"Install APK", "Path to the APK file", "Folder: " + home} {
		if !strings.Contains(out, want) {
			t.Errorf("expected the browser screen to contain %q, got:\n%s", want, out)
		}
	}
}

// A path too long for the terminal is cut from the left, so the current
// folder's name - the part that matters - stays visible.
func TestParamFormBrowserShortensALongFolderPathFromTheLeft(t *testing.T) {
	deep := filepath.Join(t.TempDir(), strings.Repeat("a-long-folder-name", 6), "Downloads")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	setHome(t, deep)

	m := newParamFormTestModel(t)
	m.width = 60
	m = dispatch(t, m, installAction())

	var line string
	for _, l := range strings.Split(m.viewParamFormBrowser(), "\n") {
		if strings.Contains(l, m.text.BrowseFolderLabel) {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("no folder line in:\n%s", m.viewParamFormBrowser())
	}
	if w := lipgloss.Width(line); w > m.width {
		t.Errorf("folder line is %d cells wide, terminal is %d: %q", w, m.width, line)
	}
	if !strings.Contains(line, "…") || !strings.HasSuffix(line, "Downloads") {
		t.Errorf("expected the path to be cut from the left and still end in Downloads, got %q", line)
	}
	// The same for a device path.
	dev := newFakeDevice()
	dev.tree["/sdcard/"+strings.Repeat("deep-", 20)] = nil
	m = newDeviceTestModel(t, dev)
	m.width = 50
	a := pullAction()
	a.Params[0].Default = "/sdcard/" + strings.Repeat("deep-", 20) + "/"
	m = dispatch(t, m, a)
	for _, l := range strings.Split(m.viewParamFormBrowser(), "\n") {
		if strings.Contains(l, m.text.BrowseDeviceFolderLabel) && lipgloss.Width(l) > m.width {
			t.Errorf("device folder line is %d cells wide, terminal is %d: %q", lipgloss.Width(l), m.width, l)
		}
	}
}

func TestParamFormWithOnlyTextParamsNeverBrowses(t *testing.T) {
	m := dispatch(t, newParamFormTestModel(t), actions.Action{
		ID: "ip", Name: "Connect", Tool: actions.ToolADB, Command: "connect {ip}",
		Params: []actions.Param{{Name: "ip", Label: "IP"}},
	})
	if m.current != screenParamForm || m.paramForm.browsing {
		t.Fatalf("a text-only form must not open a browser, current=%v browsing=%v", m.current, m.paramForm.browsing)
	}
}

func TestParamFormPickingAFileFillsTheValueAndSubmits(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	apk := filepath.Join(home, "app.apk")
	writeFile(t, apk)

	m := dispatch(t, newParamFormTestModel(t), installAction())
	m, _ = press(t, m, keyEnter)

	if m.current != screenConfirm {
		t.Fatalf("expected picking the only field's file to move on to confirmation, current=%v", m.current)
	}
	if got := m.confirm.params["apk_path"]; got != apk {
		t.Fatalf("expected the picked path %q to be the param value, got %q", apk, got)
	}
}

func TestParamFormBrowserRejectsWrongExtensionAndAcceptsUppercase(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	writeFile(t, filepath.Join(home, "a-notes.txt"))
	upper := filepath.Join(home, "z-release.APK")
	writeFile(t, upper)

	m := dispatch(t, newParamFormTestModel(t), installAction())

	// The cursor starts on a-notes.txt: not an .apk.
	m, _ = press(t, m, keyEnter)
	if !m.paramForm.browsing || m.current != screenParamForm {
		t.Fatalf("a rejected file must leave the browser open, browsing=%v current=%v", m.paramForm.browsing, m.current)
	}
	if !strings.Contains(m.paramForm.browser.status, ".apk") {
		t.Fatalf("expected a hint naming the allowed type, got %q", m.paramForm.browser.status)
	}
	if !strings.Contains(m.View(), m.paramForm.browser.status) {
		t.Fatal("expected the hint to be visible on screen")
	}

	// ...and the next key clears it, then z-release.APK (upper-case
	// extension, as Windows tools like to write it) is accepted.
	m, _ = press(t, m, keyDown)
	if m.paramForm.browser.status != "" {
		t.Fatalf("expected the hint to clear on the next key, got %q", m.paramForm.browser.status)
	}
	m, _ = press(t, m, keyEnter)
	if got := m.confirm.params["apk_path"]; got != upper {
		t.Fatalf("expected %q to be accepted despite its upper-case extension, got %q", upper, got)
	}
}

// APK Info's own picker flashes "Only .apk files can be selected." on every
// folder it opens (filepicker re-reads its stale listing); the form's browser
// must not.
func TestParamFormBrowserOpeningAFolderIsNotAWrongFileTypeWarning(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	if err := os.Mkdir(filepath.Join(home, "builds"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, "builds", "app.apk"))

	m := dispatch(t, newParamFormTestModel(t), installAction())
	m, cmd := press(t, m, keyEnter) // enter "builds"
	m = settle(t, m, cmd)

	if got, want := m.paramForm.browser.picker.CurrentDirectory, filepath.Join(home, "builds"); got != want {
		t.Fatalf("expected enter on a folder to open it, browser is at %q want %q", got, want)
	}
	if !m.paramForm.browsing || m.paramForm.browser.status != "" {
		t.Fatalf("opening a folder must neither pick nor warn, browsing=%v status=%q", m.paramForm.browsing, m.paramForm.browser.status)
	}

	m, _ = press(t, m, keyEnter) // pick app.apk
	if got := m.confirm.params["apk_path"]; got != filepath.Join(home, "builds", "app.apk") {
		t.Fatalf("expected the file inside the folder to be picked, got %q", got)
	}
}

func TestParamFormFolderBrowserPicksTheCurrentFolderWithS(t *testing.T) {
	dest := t.TempDir()
	sub := filepath.Join(dest, "out")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dest, "readme.txt"))

	a := actions.Action{
		ID: "pull", Name: "Pull", Tool: actions.ToolADB, Command: `pull "{remote}" "{dest}"`, Confirm: true,
		Params: []actions.Param{
			{Name: "remote", Label: "Remote", Default: "/sdcard/x"},
			{Name: "dest", Label: "Destination", Type: actions.ParamDir, Default: dest},
		},
	}
	m := dispatch(t, newParamFormTestModel(t), a)
	if m.paramForm.browsing {
		t.Fatal("the leading text field must not open a browser")
	}
	if got := m.paramForm.picked[1]; got != dest {
		t.Fatalf("expected the existing default folder to be pre-selected, got %q", got)
	}

	// enter on the text field -> next field is a folder field that already has
	// a value, so no automatic browser; enter on it opens one at that folder.
	m, _ = press(t, m, keyEnter)
	if m.paramForm.browsing || m.paramForm.focus != 1 {
		t.Fatalf("expected focus on the folder field without a browser, focus=%d browsing=%v", m.paramForm.focus, m.paramForm.browsing)
	}
	m, cmd := press(t, m, keyEnter)
	m = settle(t, m, cmd)
	if b := m.paramForm.browser; !m.paramForm.browsing || b.allowFiles || !b.allowDirs {
		t.Fatalf("expected a folders-only browser, browsing=%v files=%v dirs=%v", m.paramForm.browsing, b.allowFiles, b.allowDirs)
	}
	if got := m.paramForm.browser.picker.CurrentDirectory; got != dest {
		t.Fatalf("expected the browser to open at the current value %q, got %q", dest, got)
	}

	// enter descends into "out"; "s" takes the folder shown.
	m, cmd = press(t, m, keyEnter)
	m = settle(t, m, cmd)
	m, _ = press(t, m, keyRune('s'))

	if m.current != screenConfirm {
		t.Fatalf("expected the last field's pick to move on to confirmation, current=%v", m.current)
	}
	if got := m.confirm.params["dest"]; got != sub {
		t.Fatalf("expected the folder shown when pressing s (%q), got %q", sub, got)
	}
	if got := m.confirm.params["remote"]; got != "/sdcard/x" {
		t.Fatalf("expected the text field's value to be unaffected, got %q", got)
	}
}

func TestParamFormFolderBrowserDoesNotPickFiles(t *testing.T) {
	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "readme.txt"))
	a := actions.Action{
		ID: "pull", Name: "Pull", Tool: actions.ToolADB, Command: `pull "{dest}"`, Confirm: true,
		Params: []actions.Param{{Name: "dest", Label: "Destination", Type: actions.ParamDir, Default: dest}},
	}
	m := dispatch(t, newParamFormTestModel(t), a)
	m, cmd := press(t, m, keyEnter)
	m = settle(t, m, cmd)

	m, _ = press(t, m, keyEnter) // cursor is on readme.txt
	if !m.paramForm.browsing || m.current != screenParamForm {
		t.Fatalf("enter on a file in a folder browser must do nothing, browsing=%v current=%v", m.paramForm.browsing, m.current)
	}
}

func TestParamFormEscCancelsOnlyFromTheStartFolder(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	if err := os.Mkdir(filepath.Join(home, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	m := dispatch(t, newParamFormTestModel(t), installAction())
	m, cmd := press(t, m, keyEnter) // into "sub"
	m = settle(t, m, cmd)

	m, cmd = press(t, m, keyEsc) // up, not out
	m = settle(t, m, cmd)
	if !m.paramForm.browsing {
		t.Fatal("esc inside a subfolder must go up one level, not close the browser")
	}
	if got := m.paramForm.browser.picker.CurrentDirectory; got != home {
		t.Fatalf("expected esc to go back up to %q, browser is at %q", home, got)
	}

	m, _ = press(t, m, keyEsc) // at the start folder: cancel
	if m.paramForm.browsing || m.current != screenParamForm {
		t.Fatalf("esc at the start folder must return to the form, browsing=%v current=%v", m.paramForm.browsing, m.current)
	}
	if m.paramForm.picked[0] != "" {
		t.Fatalf("cancelling must not choose anything, got %q", m.paramForm.picked[0])
	}
}

func TestFileBrowserEscCancelsAtTheFilesystemRoot(t *testing.T) {
	root := filepath.VolumeName(os.TempDir()) + string(filepath.Separator)
	b := newFileBrowser(30, t.TempDir(), true, false, nil)
	b.picker.CurrentDirectory = root // user walked up past where they started

	_, _, ev := b.update(keyEsc, uiTextEN)
	if ev.kind != browseCancelled {
		t.Fatalf("esc at the filesystem root must cancel (it can't go up any further), got %v", ev.kind)
	}
}

func TestParamFormCannotRunWithAnEmptyFileField(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	a := actions.Action{
		ID: "push", Name: "Push", Tool: actions.ToolADB, Command: `push "{local}" "{remote}"`, Confirm: true,
		Params: []actions.Param{
			{Name: "local", Label: "File on this PC", Type: actions.ParamFile},
			{Name: "remote", Label: "Destination", Default: "/sdcard/Download/"},
		},
	}
	m := dispatch(t, newParamFormTestModel(t), a)
	m, _ = press(t, m, keyEsc) // leave the automatic browser without choosing
	if m.paramForm.browsing || m.current != screenParamForm {
		t.Fatalf("expected to be back on the form, browsing=%v current=%v", m.paramForm.browsing, m.current)
	}

	m, _ = press(t, m, keyTab)   // to the text field
	m, _ = press(t, m, keyEnter) // try to run
	if m.current != screenParamForm {
		t.Fatalf("running with no file chosen must be blocked, current=%v", m.current)
	}
	if m.paramForm.focus != 0 {
		t.Fatalf("expected focus to jump to the empty file field, focus=%d", m.paramForm.focus)
	}
	if m.paramForm.status != m.text.ParamPickFileFirst {
		t.Fatalf("expected the 'choose a file first' hint, got %q", m.paramForm.status)
	}
	if !strings.Contains(m.View(), m.text.ParamPickFileFirst) {
		t.Fatal("expected the hint to be visible on the form")
	}
	if !strings.Contains(m.View(), m.text.ParamNothingSelected) {
		t.Fatal("expected the empty field to say nothing is selected")
	}
}

func TestParamFormEnterIntoAnEmptyFileFieldOpensItsBrowser(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	a := actions.Action{
		ID: "x", Name: "X", Tool: actions.ToolADB, Command: `shell echo {name} "{file}"`, Confirm: true,
		Params: []actions.Param{
			{Name: "name", Label: "Name"},
			{Name: "file", Label: "File", Type: actions.ParamFile},
		},
	}
	m := dispatch(t, newParamFormTestModel(t), a)
	m, cmd := press(t, m, keyEnter) // finish the text field
	m = settle(t, m, cmd)
	if !m.paramForm.browsing || m.paramForm.focus != 1 {
		t.Fatalf("expected advancing onto an empty file field to open its browser, browsing=%v focus=%d", m.paramForm.browsing, m.paramForm.focus)
	}
}

func TestParamFormFileFieldIgnoresTyping(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	m := dispatch(t, newParamFormTestModel(t), installAction())
	m, _ = press(t, m, keyEsc) // leave the browser

	m, _ = press(t, m, keyRune('x'))
	if m.paramForm.picked[0] != "" || m.paramForm.inputs[0].Value() != "" {
		t.Fatal("a file field is chosen through its browser only; typing must not edit it")
	}
}

func TestParamFormEnterOnAFilledFileFieldReopensTheBrowserNextToIt(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	if err := os.Mkdir(filepath.Join(home, "elsewhere"), 0o755); err != nil {
		t.Fatal(err)
	}
	apk := filepath.Join(home, "elsewhere", "old.apk")
	writeFile(t, apk)

	a := installAction()
	a.Params[0].Default = apk
	m := dispatch(t, newParamFormTestModel(t), a)
	if m.paramForm.browsing {
		t.Fatal("a field that already has a valid value must not auto-open its browser")
	}
	m, cmd := press(t, m, keyEnter)
	m = settle(t, m, cmd)
	if got, want := m.paramForm.browser.picker.CurrentDirectory, filepath.Join(home, "elsewhere"); got != want {
		t.Fatalf("expected the browser to open next to the current file (%q), got %q", want, got)
	}
}

func TestInitialPickedValue(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.apk")
	writeFile(t, file)

	cwd, _ := os.Getwd()
	for _, tc := range []struct {
		name string
		p    actions.Param
		want string
	}{
		{"existing file for a file param", actions.Param{Type: actions.ParamFile, Default: file}, file},
		{"existing folder for a folder param", actions.Param{Type: actions.ParamDir, Default: dir}, dir},
		{"dot is the working directory", actions.Param{Type: actions.ParamDir, Default: "."}, cwd},
		{"folder given to a file param is no file", actions.Param{Type: actions.ParamFile, Default: dir}, ""},
		{"dot given to a file param is no file", actions.Param{Type: actions.ParamFile, Default: "."}, ""},
		{"file given to a folder param is no folder", actions.Param{Type: actions.ParamDir, Default: file}, ""},
		{"missing path", actions.Param{Type: actions.ParamFile, Default: filepath.Join(dir, "nope.apk")}, ""},
		{"no default", actions.Param{Type: actions.ParamFile}, ""},
	} {
		if got := initialPickedValue(tc.p); got != tc.want {
			t.Errorf("%s: initialPickedValue = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestParamFormShowsThePickedPathInTheFormAndKeepsTextFieldsEditable(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.apk")
	writeFile(t, file)

	a := actions.Action{
		ID: "x", Name: "X", Tool: actions.ToolADB, Command: `shell echo {t} "{f}"`,
		Params: []actions.Param{
			{Name: "t", Label: "Text", Default: "hello"},
			{Name: "f", Label: "File", Type: actions.ParamFile, Default: file},
		},
	}
	m := dispatch(t, newParamFormTestModel(t), a)
	out := m.View()
	for _, want := range []string{"Text", "hello", "File", filepath.Base(file)} {
		if !strings.Contains(out, want) {
			t.Errorf("expected the form to contain %q, got:\n%s", want, out)
		}
	}
	m, _ = press(t, m, keyRune('!'))
	if got := m.paramForm.inputs[0].Value(); got != "hello!" {
		t.Fatalf("expected typing to still edit the text field, got %q", got)
	}
}

// The browser lives in the dashboard's right pane, next to the action list -
// not on a screen of its own - with its key legend in the footer line.
func TestParamFormBrowserSitsInTheRightPane(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	m := dispatch(t, newParamFormTestModel(t), installAction())

	var folderLine string
	for _, l := range strings.Split(m.View(), "\n") {
		if strings.Contains(l, m.text.BrowseFolderLabel) {
			folderLine = l
		}
	}
	if folderLine == "" {
		t.Fatalf("no folder line in:\n%s", m.View())
	}
	// Left pane border + right pane border = four vertical bars on that row.
	if got := strings.Count(folderLine, "│"); got < 4 {
		t.Errorf("expected the folder line to sit inside the right pane (next to the left one), got %q", folderLine)
	}
	if !strings.Contains(m.View(), m.text.BrowseFileFooter) {
		t.Errorf("expected the browser's key legend in the footer, got:\n%s", m.View())
	}
}

// The browser has fixed chrome (name, label, folder, status) inside a pane of
// fixed size: at every terminal size the pane content must fit its pane and
// the footer with the key legend must stay on screen.
func TestParamFormBrowserFitsTheRightPane(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	for i := 0; i < 60; i++ {
		writeFile(t, filepath.Join(home, strings.Repeat("f", 1+i%5)+string(rune('a'+i%26))+string(rune('a'+i/26))+".txt"))
	}
	// A name far wider than any pane must be cut, not wrapped into extra rows.
	writeFile(t, filepath.Join(home, "0-"+strings.Repeat("very-long-file-name-", 12)+".txt")) // sorts first, so it is on screen

	for _, size := range []struct{ w, h int }{{120, 20}, {120, 24}, {120, 40}, {80, 24}, {60, 24}} {
		m := newParamFormTestModel(t)
		m.width, m.height = size.w, size.h
		m = dispatch(t, m, installAction())
		m.paramForm.browser.status = "Only .apk files can be selected."

		view := m.viewParamFormBrowser()
		_, paneH := paneContentSize(0, bodyHeight(size.h))
		if got := lipgloss.Height(view); got > paneH {
			t.Errorf("%dx%d: browser content is %d rows, its pane has %d\n%s", size.w, size.h, got, paneH, view)
		}
		for _, l := range strings.Split(view, "\n") {
			if w := lipgloss.Width(l); w > m.rightPaneContentWidth() {
				t.Errorf("%dx%d: row is %d cells wide, the pane has %d: %q", size.w, size.h, w, m.rightPaneContentWidth(), l)
			}
		}
		out := m.View()
		if got := lipgloss.Height(out); got > size.h-1 {
			t.Errorf("%dx%d: screen is %d lines, must fit in %d (last row stays free)\n%s", size.w, size.h, got, size.h-1, out)
		}
		if size.w >= 80 && !strings.Contains(out, m.text.BrowseFileFooter) {
			t.Errorf("%dx%d: the footer must stay visible, got:\n%s", size.w, size.h, out)
		}
		if !strings.Contains(view, "Only .apk files can be selected.") && size.w >= 80 {
			t.Errorf("%dx%d: the status line must stay visible, got:\n%s", size.w, size.h, view)
		}
	}
}

func TestParamFormBrowserFollowsTerminalResize(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	m := dispatch(t, newParamFormTestModel(t), installAction())

	updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 50})
	m = updated.(Model)
	if got, want := m.paramForm.browser.picker.Height, fileBrowserHeight(50); got != want {
		t.Fatalf("expected the open browser to resize to %d rows, got %d", want, got)
	}
}

func TestParamFormFolderBrowserShowsItsOwnFooter(t *testing.T) {
	dest := t.TempDir()
	a := actions.Action{
		ID: "pull", Name: "Pull", Tool: actions.ToolADB, Command: `pull "{dest}"`,
		Params: []actions.Param{{Name: "dest", Label: "Destination", Type: actions.ParamDir, Default: dest}},
	}
	m := dispatch(t, newParamFormTestModel(t), a)
	m, cmd := press(t, m, keyEnter)
	m = settle(t, m, cmd)

	if out := m.View(); !strings.Contains(out, m.text.BrowseDirFooter) || !strings.Contains(out, "[s]") {
		t.Fatalf("expected the folder browser to advertise how to pick a folder, got:\n%s", out)
	}
}

func TestEllipsizeLeft(t *testing.T) {
	for _, tc := range []struct {
		in    string
		width int
		want  string
	}{
		{"/a/b/c.apk", 40, "/a/b/c.apk"},
		{"/a/b/c.apk", 0, "/a/b/c.apk"},
		{"/very/long/path/to/app.apk", 12, "…/to/app.apk"},
	} {
		got := ellipsizeLeft(tc.in, tc.width)
		if got != tc.want {
			t.Errorf("ellipsizeLeft(%q, %d) = %q, want %q", tc.in, tc.width, got, tc.want)
		}
		if tc.width > 0 && lipgloss.Width(got) > tc.width {
			t.Errorf("ellipsizeLeft(%q, %d) = %q is wider than %d", tc.in, tc.width, got, tc.width)
		}
	}
}

func TestCleanExtensionsAndMatching(t *testing.T) {
	got := cleanExtensions([]string{"APK", " .Zip ", "", "  "})
	if len(got) != 2 || got[0] != ".apk" || got[1] != ".zip" {
		t.Fatalf("cleanExtensions = %v, want [.apk .zip]", got)
	}
	if exts := cleanExtensions([]string{""}); len(exts) != 0 || !hasAnyExtension("anything.bin", exts) {
		t.Fatal("a blank extension must mean 'no restriction', not 'nothing matches'")
	}
	for name, want := range map[string]bool{"a.apk": true, "A.APK": true, "b.zip": true, "c.txt": false, "apk": false} {
		if got := hasAnyExtension(name, cleanExtensions([]string{".apk", "zip"})); got != want {
			t.Errorf("hasAnyExtension(%q) = %v, want %v", name, got, want)
		}
	}
}
