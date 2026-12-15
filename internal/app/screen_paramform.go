package app

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"android-toolbox/internal/actions"
)

// paramFormScreen collects an action's parameter values. A param is either a
// text field (inputs[i]) or - for actions.Param Type "file"/"dir"/"path" - a
// field whose value is chosen in an interactive file browser (on this PC or
// on the device) instead of being typed (picked[i]), so nobody has to guess
// a path. Both slices are indexed
// like action.Params; the entry that doesn't apply to a param stays unused.
type paramFormScreen struct {
	action actions.Action
	inputs []textinput.Model
	picked []string
	focus  int

	// browsing is true while the file browser for Params[focus] is open; it
	// then replaces the form in the right pane (see viewParamFormBrowser).
	// Which of the two browsers is in use follows from that param's Location.
	browsing   bool
	browser    fileBrowser    // this PC
	devBrowser deviceBrowser  // the Android device
	pkgBrowser packageBrowser // the apps installed on the device

	// status is a warning shown under the fields, e.g. when submitting with a
	// file/folder field still empty. Cleared by the next key press.
	status string
}

func newParamFormScreen(a actions.Action) paramFormScreen {
	inputs := make([]textinput.Model, len(a.Params))
	picked := make([]string, len(a.Params))
	for i, p := range a.Params {
		ti := textinput.New()
		if p.IsPicker() {
			picked[i] = initialPickedValue(p)
		} else {
			// No placeholder text here: the field's label is already shown as
			// its own caption line right above the input (see viewParamForm),
			// so echoing it again as a placeholder would just show the same
			// text twice whenever the field is empty.
			ti.SetValue(p.Default)
			ti.CursorEnd()
		}
		inputs[i] = ti
	}
	f := paramFormScreen{action: a, inputs: inputs, picked: picked}
	f.setFocus(0)
	return f
}

// initialPickedValue is a file/folder param's starting value: its default if
// that names something usable, otherwise empty, i.e. "nothing chosen yet".
//
// On this PC the default must actually exist and be the right kind (a folder
// for "dir", a file for "file"/"path" - so a leftover "." never silently
// selects the working directory to push), and is made absolute so what the
// user sees is what runs: the built-in download destination's "." shows up
// as the working directory. On the device nothing can be checked up front, so
// an absolute default is taken as is - except a trailing slash on a file/path
// param, which only names where the browser should open.
func initialPickedValue(p actions.Param) string {
	if p.Default == "" {
		return ""
	}
	if p.Type == actions.ParamPackage {
		// A package name needs no checking up front; the picker marks it if
		// the device has it.
		return strings.TrimSpace(p.Default)
	}
	if p.OnDevice() {
		switch {
		case !strings.HasPrefix(p.Default, "/"):
			return ""
		case p.Type == actions.ParamDir:
			return path.Clean(p.Default)
		case strings.HasSuffix(p.Default, "/"):
			return ""
		}
		return p.Default
	}
	info, err := os.Stat(p.Default)
	if err != nil || info.IsDir() != (p.Type == actions.ParamDir) {
		return ""
	}
	abs, err := filepath.Abs(p.Default)
	if err != nil {
		return p.Default
	}
	return abs
}

// setFocus moves the form's focus to field i, blurring the previous text
// input and focusing the new one (picker fields have no cursor to move).
func (p *paramFormScreen) setFocus(i int) {
	if p.focus >= 0 && p.focus < len(p.inputs) && !p.action.Params[p.focus].IsPicker() {
		p.inputs[p.focus].Blur()
	}
	p.focus = i
	if i >= 0 && i < len(p.inputs) && !p.action.Params[i].IsPicker() {
		p.inputs[i].Focus()
	}
}

func (p paramFormScreen) values() map[string]string {
	values := make(map[string]string, len(p.inputs))
	for i, param := range p.action.Params {
		if param.IsPicker() {
			values[param.Name] = p.picked[i]
		} else {
			values[param.Name] = p.inputs[i].Value()
		}
	}
	return values
}

// firstUnpicked returns the index of the first file/folder field with
// nothing chosen, or -1. Running with such a field empty would just hand the
// command a blank path (or silently fall back to a default that isn't a
// valid file) and fail with a confusing adb error.
func (p paramFormScreen) firstUnpicked() int {
	for i, param := range p.action.Params {
		if param.IsPicker() && p.picked[i] == "" {
			return i
		}
	}
	return -1
}

// openFocusedBrowser opens the file browser for the focused file/folder
// field, starting next to whatever is already chosen there. For a device
// field the first listing is fetched asynchronously, so the browser opens
// empty and fills in a moment later.
func (m Model) openFocusedBrowser() (Model, tea.Cmd) {
	f := &m.paramForm
	p := f.action.Params[f.focus]
	f.browsing = true
	f.status = ""

	if p.Type == actions.ParamPackage {
		b := newPackageBrowser(m.ctx, m.dashboard.serial, m.listPackages(), m.height, f.picked[f.focus])
		var cmd tea.Cmd
		f.pkgBrowser, cmd = b.open()
		return m, cmd
	}

	if p.OnDevice() {
		dir, focus := deviceStartDir(f.picked[f.focus], p.Default, p.AllowsFiles())
		b := newDeviceBrowser(m.ctx, m.dashboard.serial, m.listDeviceDir(), m.height, dir, p.AllowsFiles(), p.AllowsDirs(), p.Extensions)
		var cmd tea.Cmd
		f.devBrowser, cmd = b.open(dir, focus)
		return m, cmd
	}

	f.browser = newFileBrowser(m.height, browseStartDir(f.picked[f.focus]), p.AllowsFiles(), p.AllowsDirs(), p.Extensions)
	return m, f.browser.picker.Init()
}

// browseIfUnpicked opens the browser right away if the focused field is a
// file/folder field with nothing chosen yet - so e.g. Install APK lands
// straight in the file browser, the way the APK Info tool does, instead of
// making the user press enter on an empty field first.
func (m Model) browseIfUnpicked() (Model, tea.Cmd) {
	f := m.paramForm
	if f.focus < len(f.action.Params) && f.action.Params[f.focus].IsPicker() && f.picked[f.focus] == "" {
		return m.openFocusedBrowser()
	}
	return m, nil
}

// advanceParamForm is what enter does on a finished field: on to the next
// one (opening its browser if it's an empty file/folder field), or - after
// the last one - on to confirmation/execution.
func (m Model) advanceParamForm() (tea.Model, tea.Cmd) {
	f := &m.paramForm
	if f.focus < len(f.inputs)-1 {
		f.setFocus(f.focus + 1)
		return m.browseIfUnpicked()
	}
	return m.submitParamForm()
}

func (m Model) submitParamForm() (tea.Model, tea.Cmd) {
	f := &m.paramForm
	if i := f.firstUnpicked(); i >= 0 {
		f.setFocus(i)
		switch f.action.Params[i].Type {
		case actions.ParamPackage:
			f.status = m.text.ParamPickAppFirst
		case actions.ParamDir:
			f.status = m.text.ParamPickFolderFirst
		case actions.ParamPath:
			f.status = m.text.ParamPickPathFirst
		default:
			f.status = m.text.ParamPickFileFirst
		}
		return m, nil
	}

	a := f.action
	values := f.values()
	if a.Confirm {
		m.confirm = newConfirmScreen(a, values, m.text, m.huhTheme, m.rightPaneContentWidth())
		m.current = screenConfirm
		return m, nil
	}
	return m.beginExecution(a, values)
}

func (m Model) updateParamForm(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.paramForm.browsing {
		return m.updateParamFormBrowsing(msg)
	}

	switch msg := msg.(type) {
	case tea.KeyMsg:
		m.paramForm.status = ""
		switch msg.String() {
		case "esc":
			m.current = screenDashboard
			return m, nil
		case "tab", "shift+tab", "down", "up":
			f := &m.paramForm
			next := f.focus
			if msg.String() == "shift+tab" || msg.String() == "up" {
				next--
			} else {
				next++
			}
			if next >= len(f.inputs) {
				next = 0
			}
			if next < 0 {
				next = len(f.inputs) - 1
			}
			f.setFocus(next)
			return m, nil
		case "enter":
			if m.paramForm.action.Params[m.paramForm.focus].IsPicker() {
				return m.openFocusedBrowser()
			}
			return m.advanceParamForm()
		}
	}

	// Only text fields take typed input; a file/folder field is changed
	// exclusively through its browser.
	f := &m.paramForm
	if f.action.Params[f.focus].IsPicker() {
		return m, nil
	}
	var cmd tea.Cmd
	f.inputs[f.focus], cmd = f.inputs[f.focus].Update(msg)
	return m, cmd
}

// updateParamFormBrowsing routes everything to the open file browser until
// it picks something (which fills the field and moves on, exactly like enter
// on a finished text field) or is cancelled (back to the form, field
// unchanged).
func (m Model) updateParamFormBrowsing(msg tea.Msg) (tea.Model, tea.Cmd) {
	f := &m.paramForm
	var cmd tea.Cmd
	var ev fileBrowserEvent
	switch p := f.action.Params[f.focus]; {
	case p.Type == actions.ParamPackage:
		f.pkgBrowser, cmd, ev = f.pkgBrowser.update(msg, m.text)
	case p.OnDevice():
		f.devBrowser, cmd, ev = f.devBrowser.update(msg, m.text)
	default:
		f.browser, cmd, ev = f.browser.update(msg, m.text)
	}

	switch ev.kind {
	case browseCancelled:
		f.browsing = false
		return m, nil
	case browsePicked:
		f.browsing = false
		f.picked[f.focus] = ev.path
		f.status = ""
		return m.advanceParamForm()
	}
	return m, cmd
}

// viewParamForm renders the RIGHT pane's content while collecting an
// action's parameters. The left pane and header/footer are composed
// separately in app.go (see isDashboardCluster).
func (m Model) viewParamForm() string {
	if m.paramForm.browsing {
		return m.viewParamFormBrowser()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n", m.styles.Highlight.Render(m.paramForm.action.Name))
	for i, p := range m.paramForm.action.Params {
		label := p.Label
		if label == "" {
			label = p.Name
		}
		marker := "  "
		if i == m.paramForm.focus {
			marker = m.styles.Highlight.Render("> ")
		}
		if p.IsPicker() {
			fmt.Fprintf(&b, "%s%s\n  %s\n", marker, label, m.renderPickedValue(i))
			continue
		}
		fmt.Fprintf(&b, "%s%s\n  %s\n", marker, label, m.paramForm.inputs[i].View())
	}
	if m.paramForm.status != "" {
		fmt.Fprintf(&b, "\n%s\n", m.styles.Warn.Render(m.paramForm.status))
	}
	return b.String()
}

// renderPickedValue is how a file/folder field shows up in the form: the
// chosen path (shortened from the left to fit the pane, since the end of a
// path is the informative part) or a hint that nothing is chosen yet, plus -
// on the focused field - the key that opens the browser.
func (m Model) renderPickedValue(i int) string {
	focused := i == m.paramForm.focus
	hint := ""
	if focused {
		hint = "  " + m.styles.Subtle.Render(m.text.ParamBrowseHint)
	}
	value := m.paramForm.picked[i]
	if value == "" {
		return m.styles.Subtle.Render(m.text.ParamNothingSelected) + hint
	}
	// Leave room for the 2-space indent and the hint.
	room := m.rightPaneContentWidth() - 2 - lipgloss.Width(hint)
	return ellipsizeLeft(value, room) + hint
}

// ellipsizeLeft shortens s to at most width cells by cutting from the
// front ("…/Downloads/app.apk"). A non-positive width means "don't know" and
// leaves s alone.
func ellipsizeLeft(s string, width int) string {
	if width <= 0 || lipgloss.Width(s) <= width {
		return s
	}
	runes := []rune(s)
	for len(runes) > 0 && lipgloss.Width("…"+string(runes)) > width {
		runes = runes[1:]
	}
	return "…" + string(runes)
}

// browseFooter picks the key legend for what a browser can pick.
func browseFooter(t uiText, files, dirs bool) string {
	switch {
	case files && dirs:
		return t.BrowsePathFooter
	case dirs:
		return t.BrowseDirFooter
	}
	return t.BrowseFileFooter
}

// viewParamFormBrowser renders the open file browser as the right pane's
// content, in place of the form: the action's name, the field's label, the
// folder being shown, the list, and a status slot. Its key legend goes in the
// footer line (see dashboardClusterFooter).
//
// The pane is narrower than the terminal, so nothing here may be wider than
// it: a row that was would wrap and push the list taller than its budget
// (see fileBrowserHeight). Instead the folder path is cut from the left (its
// end is the part that matters), file names are cut from the right, and a
// long status message wraps within its fixed slot.
func (m Model) viewParamFormBrowser() string {
	f := m.paramForm
	p := f.action.Params[f.focus]
	label := p.Label
	if label == "" {
		label = p.Name
	}
	width := m.rightPaneContentWidth()
	fit := func(s string) string { return ansi.Truncate(s, width, "…") }

	// The third row names where the browser is: the folder being shown, or -
	// for the app picker - the filter typed so far.
	var head, list, status string
	switch {
	case p.Type == actions.ParamPackage:
		b := f.pkgBrowser
		head, list = m.packageFilterLine(b, width), b.view(m.text)
		switch {
		case b.status != "":
			status = m.styles.Warn.Render(b.status)
		case b.loading:
			status = m.styles.Subtle.Render(m.text.BrowseLoading)
		}
	case p.OnDevice():
		b := f.devBrowser
		folder := b.cwd
		if folder == "" {
			folder = b.startDir // first listing still on its way
		}
		head, list = folderLine(m.text.BrowseDeviceFolderLabel, folder, width), b.view(m.text)
		switch {
		case b.status != "":
			status = m.styles.Warn.Render(b.status)
		case b.loading:
			status = m.styles.Subtle.Render(m.text.BrowseLoading)
		}
	default:
		b := f.browser
		head, list = folderLine(m.text.BrowseFolderLabel, b.picker.CurrentDirectory, width), strings.TrimSuffix(b.picker.View(), "\n")
		if b.status != "" {
			status = m.styles.Warn.Render(b.status)
		}
	}

	rows := strings.Split(list, "\n")
	for i := range rows {
		rows[i] = fit(rows[i])
	}

	// The status slot is always exactly browseStatusRows lines (blank when
	// there's no message) so the list never jumps around.
	statusRows := strings.Split(ansi.Wrap(status, width, ""), "\n")
	for len(statusRows) < browseStatusRows {
		statusRows = append(statusRows, "")
	}
	statusRows = statusRows[:browseStatusRows]

	return m.styles.Highlight.Render(fit(f.action.Name)) + "\n" +
		fit(label) + "\n" +
		m.styles.Subtle.Render(fit(head)) + "\n" +
		strings.Join(rows, "\n") + "\n" +
		strings.Join(statusRows, "\n")
}

// minBrowseFolderRoom is the least room worth leaving for the path itself
// when it shares a line with its "Folder:" label.
const minBrowseFolderRoom = 12

// folderLine is "Folder: <path>" if there's a sensible amount of room for the
// path after the label, otherwise just the path - cut from the left either
// way, since a path's end is the part that matters.
func folderLine(label, folder string, width int) string {
	room := width - lipgloss.Width(label) - 1
	if room < minBrowseFolderRoom {
		return ellipsizeLeft(folder, width)
	}
	return label + " " + ellipsizeLeft(folder, room)
}

// packageFilterLine is the app picker's third row: the filter typed so far
// (with a cursor) and how many apps it leaves.
func (m Model) packageFilterLine(b packageBrowser, width int) string {
	line := m.text.BrowsePackageFilterLabel + " " + b.filter + "▏"
	if b.loaded {
		countFmt := m.text.BrowsePackageCountFmt
		if b.includeSystem {
			countFmt = m.text.BrowsePackageCountSystemFmt
		}
		line += "   " + fmt.Sprintf(countFmt, len(b.matches), len(b.all))
	}
	return line
}
