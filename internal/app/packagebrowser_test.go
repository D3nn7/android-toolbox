package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"android-toolbox/internal/actions"
)

// fakePackages is an in-memory device behind the packageLister seam.
type fakePackages struct {
	user, system []string
	err          error
	calls        []bool // includeSystem of each listing, in order
}

func (f *fakePackages) list(_ context.Context, _ string, includeSystem bool) ([]string, error) {
	f.calls = append(f.calls, includeSystem)
	if f.err != nil {
		return nil, f.err
	}
	out := append([]string(nil), f.user...)
	if includeSystem {
		out = append(out, f.system...)
	}
	// Like adb.Client.ListPackages: sorted case-insensitively.
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out, nil
}

func newFakePackages() *fakePackages {
	return &fakePackages{
		user:   []string{"com.android.chrome", "com.whatsapp", "org.mozilla.firefox", "com.Example.Notes"},
		system: []string{"android", "com.android.settings", "com.android.systemui"},
	}
}

// uninstallAction mirrors the built-in Uninstall App (with its confirm step,
// so a finished form stops at the confirmation screen).
func uninstallAction() actions.Action {
	return actions.Action{
		ID: "uninstall", Name: "Uninstall App", Tool: actions.ToolADB, Command: "uninstall {package}", Confirm: true,
		Params: []actions.Param{{Name: "package", Label: "App to uninstall", Type: actions.ParamPackage}},
	}
}

func newPackageTestModel(t *testing.T, pk *fakePackages) Model {
	t.Helper()
	m := newParamFormTestModel(t)
	m.packageLister = pk.list
	return m
}

func openPackages(t *testing.T, pk *fakePackages, a actions.Action) Model {
	t.Helper()
	return dispatch(t, newPackageTestModel(t, pk), a)
}

// typeText types s into the open app picker.
func typeText(t *testing.T, m Model, s string) Model {
	t.Helper()
	for _, r := range s {
		m, _ = press(t, m, keyRune(r))
	}
	return m
}

// pressSettle presses a key and delivers the package listing it triggered.
func pressSettle(t *testing.T, m Model, key tea.KeyMsg) Model {
	t.Helper()
	m, cmd := press(t, m, key)
	return settle(t, m, cmd)
}

func TestAppPickerOpensStraightAwayAndListsUserApps(t *testing.T) {
	pk := newFakePackages()
	m := openPackages(t, pk, uninstallAction())

	if m.current != screenParamForm || !m.paramForm.browsing {
		t.Fatalf("expected the app picker to open at once, current=%v browsing=%v", m.current, m.paramForm.browsing)
	}
	out := m.View()
	for _, want := range []string{"Uninstall App", "App to uninstall", "com.android.chrome", "com.whatsapp", "org.mozilla.firefox", "4 of 4 apps", m.text.BrowsePackageFooter} {
		if !strings.Contains(out, want) {
			t.Errorf("expected the picker to show %q, got:\n%s", want, out)
		}
	}
	if strings.Contains(out, "com.android.settings") {
		t.Errorf("system apps must not be listed by default, got:\n%s", out)
	}
	if strings.Contains(out, m.text.BrowseLoading) {
		t.Error("the loading hint must go away once the listing arrived")
	}
	if len(pk.calls) != 1 || pk.calls[0] {
		t.Fatalf("expected exactly one listing of user apps, got %v", pk.calls)
	}
	// The picker shows the listing in the order adb's lister delivers it.
	if got := m.paramForm.pkgBrowser.matches; len(got) != 4 || got[0] != "com.android.chrome" {
		t.Fatalf("unexpected matches %v", got)
	}
}

func TestAppPickerFiltersByTypingAndPicksWithEnter(t *testing.T) {
	pk := newFakePackages()
	m := openPackages(t, pk, uninstallAction())

	m = typeText(t, m, "ANDROID chr") // two terms, any case
	if got := m.paramForm.pkgBrowser.matches; len(got) != 1 || got[0] != "com.android.chrome" {
		t.Fatalf("expected only Chrome to match, got %v", got)
	}
	if out := m.View(); !strings.Contains(out, "1 of 4 apps") || !strings.Contains(out, "Filter: ANDROID chr") {
		t.Errorf("expected the filter and the match count on screen, got:\n%s", out)
	}

	m, _ = press(t, m, keyEnter)
	if m.current != screenConfirm {
		t.Fatalf("expected picking the only field to move on to the confirmation, current=%v", m.current)
	}
	if got := m.confirm.params["package"]; got != "com.android.chrome" {
		t.Fatalf("got %q, want com.android.chrome", got)
	}
}

func TestAppPickerMovesWithArrowKeysAndKeepsLettersForTheFilter(t *testing.T) {
	pk := newFakePackages()
	m := openPackages(t, pk, uninstallAction())

	m, _ = press(t, m, keyDown)
	m, _ = press(t, m, keyDown)
	if got := m.paramForm.pkgBrowser.current(); got != "com.whatsapp" {
		// sorted case-insensitively: chrome, Example.Notes, whatsapp, firefox
		t.Fatalf("expected the cursor on the third app, got %q", got)
	}
	// j/k must filter, not move.
	m = typeText(t, m, "jk")
	if got := m.paramForm.pkgBrowser.filter; got != "jk" {
		t.Fatalf("letters belong to the filter, got %q", got)
	}
	if len(m.paramForm.pkgBrowser.matches) != 0 || !strings.Contains(m.View(), m.text.BrowseNoMatchingApps) {
		t.Fatalf("expected an explicit 'no app matches', got:\n%s", m.View())
	}
	// ...and enter with nothing under the cursor must not pick anything.
	m, _ = press(t, m, keyEnter)
	if m.current != screenParamForm || !m.paramForm.browsing || m.paramForm.picked[0] != "" {
		t.Fatalf("enter without a match must do nothing, current=%v picked=%q", m.current, m.paramForm.picked[0])
	}
}

func TestAppPickerEscClearsTheFilterFirstThenCancels(t *testing.T) {
	pk := newFakePackages()
	m := openPackages(t, pk, uninstallAction())

	m = typeText(t, m, "whats")
	m, _ = press(t, m, keyEsc)
	if !m.paramForm.browsing || m.paramForm.pkgBrowser.filter != "" || len(m.paramForm.pkgBrowser.matches) != 4 {
		t.Fatalf("first esc must only clear the filter, browsing=%v filter=%q", m.paramForm.browsing, m.paramForm.pkgBrowser.filter)
	}
	m, _ = press(t, m, keyEsc)
	if m.paramForm.browsing || m.current != screenParamForm || m.paramForm.picked[0] != "" {
		t.Fatalf("second esc must go back to the form unchanged, browsing=%v current=%v picked=%q", m.paramForm.browsing, m.current, m.paramForm.picked[0])
	}
}

func TestAppPickerBackspaceDeletesWholeCharacters(t *testing.T) {
	pk := newFakePackages()
	pk.user = append(pk.user, "de.bäckerei.app")
	m := openPackages(t, pk, uninstallAction())

	m = typeText(t, m, "bä")
	if got := len(m.paramForm.pkgBrowser.matches); got != 1 {
		t.Fatalf("expected the umlaut app to match, got %d", got)
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyBackspace})
	if got := m.paramForm.pkgBrowser.filter; got != "b" {
		t.Fatalf("backspace must remove the whole ä, got %q", got)
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlU})
	if m.paramForm.pkgBrowser.filter != "" {
		t.Fatal("ctrl+u must clear the filter")
	}
}

func TestAppPickerTabTogglesSystemAppsAndKeepsTheCursorOnTheSameApp(t *testing.T) {
	pk := newFakePackages()
	m := openPackages(t, pk, uninstallAction())

	m = typeText(t, m, "com.")
	m, _ = press(t, m, keyDown) // chrome -> Example.Notes
	if got := m.paramForm.pkgBrowser.current(); got != "com.Example.Notes" {
		t.Fatalf("setup: cursor on %q", got)
	}

	m = pressSettle(t, m, keyTab)
	if got := pk.calls; len(got) != 2 || !got[1] {
		t.Fatalf("expected a second listing including system apps, got %v", got)
	}
	b := m.paramForm.pkgBrowser
	if len(b.all) != 7 || !b.includeSystem {
		t.Fatalf("expected all 7 apps after toggling, got %d (system=%v)", len(b.all), b.includeSystem)
	}
	if got := b.current(); got != "com.Example.Notes" {
		t.Fatalf("the cursor must stay on the same app across the reload, got %q", got)
	}
	if out := m.View(); !strings.Contains(out, "of 7 apps incl. system apps") || !strings.Contains(out, "com.android.settings") {
		t.Errorf("expected system apps and the matching count, got:\n%s", out)
	}
	if got := m.paramForm.pkgBrowser.filter; got != "com." {
		t.Errorf("the filter must survive the reload, got %q", got)
	}

	m = pressSettle(t, m, keyTab)
	if len(m.paramForm.pkgBrowser.all) != 4 || m.paramForm.pkgBrowser.includeSystem {
		t.Fatal("a second tab must switch the system apps off again")
	}
}

func TestAppPickerReopenedPutsTheCursorOnTheChosenApp(t *testing.T) {
	pk := newFakePackages()
	a := uninstallAction()
	a.Params[0].Default = "com.whatsapp"
	m := openPackages(t, pk, a)

	if m.paramForm.picked[0] != "com.whatsapp" {
		t.Fatalf("a package default must preselect it, got %q", m.paramForm.picked[0])
	}
	// With a value already chosen nothing opens by itself.
	if m.paramForm.browsing {
		t.Fatal("a form with its app already chosen must not open the picker by itself")
	}
	m = openFocused(t, m)
	if got := m.paramForm.pkgBrowser.current(); got != "com.whatsapp" {
		t.Fatalf("the cursor must start on the chosen app, got %q", got)
	}
}

// openFocused presses enter on the form's focused field and delivers the
// listing that starts.
func openFocused(t *testing.T, m Model) Model {
	t.Helper()
	return pressSettle(t, m, keyEnter)
}

func TestAppPickerShowsAListingErrorAndStaysUsable(t *testing.T) {
	pk := newFakePackages()
	pk.err = errors.New("error: device offline")
	m := openPackages(t, pk, uninstallAction())

	if !m.paramForm.browsing {
		t.Fatal("a failed listing must not close the picker")
	}
	if out := m.View(); !strings.Contains(out, "Cannot list apps: error: device offline") {
		t.Fatalf("expected adb's own message, got:\n%s", out)
	}
	// Retrying works once the device is back.
	pk.err = nil
	m = pressSettle(t, m, tea.KeyMsg{Type: tea.KeyCtrlR})
	if len(m.paramForm.pkgBrowser.matches) != 4 {
		t.Fatalf("expected ctrl+r to list again, got %v", m.paramForm.pkgBrowser.matches)
	}
	if strings.Contains(m.View(), "Cannot list apps") {
		t.Error("the error must be gone after a successful listing")
	}
}

func TestAppPickerSaysSoWhenTheDeviceHasNoApps(t *testing.T) {
	pk := &fakePackages{}
	m := openPackages(t, pk, uninstallAction())
	if !strings.Contains(m.View(), m.text.BrowseNoApps) {
		t.Fatalf("expected '(no apps found)', got:\n%s", m.View())
	}
}

func TestAppPickerIgnoresAnswersToOlderRequests(t *testing.T) {
	pk := newFakePackages()
	m := newPackageTestModel(t, pk)
	updated, cmd := m.dispatchAction(uninstallAction())
	m = updated.(Model)
	stale := packageListMsg{id: m.paramForm.pkgBrowser.id, req: m.paramForm.pkgBrowser.req - 1, pkgs: []string{"stale.app"}}
	updated, _ = m.Update(stale)
	m = updated.(Model)
	if len(m.paramForm.pkgBrowser.all) != 0 {
		t.Fatalf("a stale answer must be ignored, got %v", m.paramForm.pkgBrowser.all)
	}
	foreign := packageListMsg{id: m.paramForm.pkgBrowser.id + 1000, req: m.paramForm.pkgBrowser.req, pkgs: []string{"foreign.app"}}
	updated, _ = m.Update(foreign)
	m = updated.(Model)
	if len(m.paramForm.pkgBrowser.all) != 0 {
		t.Fatalf("another browser's answer must be ignored, got %v", m.paramForm.pkgBrowser.all)
	}
	m = settle(t, m, cmd)
	if len(m.paramForm.pkgBrowser.all) != 4 {
		t.Fatalf("the real answer must still be applied, got %v", m.paramForm.pkgBrowser.all)
	}
}

func TestSubmittingWithoutAnAppChosenSaysWhatToDo(t *testing.T) {
	pk := newFakePackages()
	m := openPackages(t, pk, uninstallAction())
	m, _ = press(t, m, keyEsc) // leave the picker without choosing
	updated, _ := m.submitParamForm()
	m = updated.(Model)
	if m.current != screenParamForm || m.paramForm.status != m.text.ParamPickAppFirst {
		t.Fatalf("expected the form to ask for an app, current=%v status=%q", m.current, m.paramForm.status)
	}
}

func TestAppPickerScrollsLongListsAndFitsTheRightPane(t *testing.T) {
	pk := &fakePackages{}
	for i := 0; i < 120; i++ {
		pk.user = append(pk.user, fmt.Sprintf("com.example.app%03d", i))
	}

	for _, h := range []int{20, 24, 40} {
		m := newPackageTestModel(t, pk)
		m.height = h
		m = dispatch(t, m, uninstallAction())

		for i := 0; i < 119; i++ {
			m, _ = press(t, m, keyDown)
		}
		view := m.viewParamFormBrowser()
		if !strings.Contains(view, "com.example.app119") {
			t.Errorf("height %d: the cursor row must stay visible, got:\n%s", h, view)
		}
		if strings.Contains(view, "com.example.app000") {
			t.Errorf("height %d: the top must have scrolled off", h)
		}
		_, paneH := paneContentSize(0, bodyHeight(h))
		if got := lipgloss.Height(view); got > paneH {
			t.Errorf("height %d: content is %d rows, the pane has %d", h, got, paneH)
		}
		if got := lipgloss.Height(m.View()); got > h-1 {
			t.Errorf("height %d: screen is %d lines, must fit in %d", h, got, h-1)
		}
		if !strings.Contains(m.View(), m.text.BrowsePackageFooter) {
			t.Errorf("height %d: the key legend must stay visible", h)
		}

		m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyHome})
		if !strings.Contains(m.viewParamFormBrowser(), "com.example.app000") {
			t.Errorf("height %d: home must jump back to the top", h)
		}
	}
}

func TestAppPickerFollowsTerminalResize(t *testing.T) {
	m := openPackages(t, newFakePackages(), uninstallAction())
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 50})
	if got, want := updated.(Model).paramForm.pkgBrowser.height, fileBrowserHeight(50); got != want {
		t.Fatalf("expected the open picker to resize to %d rows, got %d", want, got)
	}
}
