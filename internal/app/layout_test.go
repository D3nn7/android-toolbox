package app

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"android-toolbox/internal/actions"
	"android-toolbox/internal/config"
)

func TestPaneWidthsRegularTerminal(t *testing.T) {
	left, right := paneWidths(120)
	if left < minLeftPaneWidth || left > maxLeftPaneWidth {
		t.Fatalf("left = %d, want within [%d, %d]", left, minLeftPaneWidth, maxLeftPaneWidth)
	}
	if left+right+paneGap != 120 {
		t.Fatalf("left(%d)+right(%d)+gap(%d) = %d, want 120", left, right, paneGap, left+right+paneGap)
	}
}

func TestPaneWidthsNarrowTerminalSplitsEvenlyInstead(t *testing.T) {
	left, right := paneWidths(20)
	if left != 10 {
		t.Fatalf("expected an even split (10) for a terminal narrower than the minimums, got left=%d", left)
	}
	if right < 0 {
		t.Fatalf("right must never be negative, got %d", right)
	}
}

func TestPaneWidthsZeroOrNegative(t *testing.T) {
	for _, w := range []int{0, -5} {
		left, right := paneWidths(w)
		if left != 0 || right != 0 {
			t.Fatalf("paneWidths(%d) = (%d, %d), want (0, 0)", w, left, right)
		}
	}
}

func TestBodyHeightHasAFloor(t *testing.T) {
	if got := bodyHeight(0); got < 5 {
		t.Fatalf("bodyHeight(0) = %d, want >= 5 (floor)", got)
	}
	if got := bodyHeight(-10); got < 5 {
		t.Fatalf("bodyHeight(-10) = %d, want >= 5 (floor)", got)
	}
}

func TestPaneContentSizeSubtractsFrameAndHasFloor(t *testing.T) {
	w, h := paneContentSize(40, 20)
	if w != 40-paneFrameWidth || h != 20-paneFrameHeight {
		t.Fatalf("paneContentSize(40, 20) = (%d, %d), want (%d, %d)", w, h, 40-paneFrameWidth, 20-paneFrameHeight)
	}

	w, h = paneContentSize(1, 1)
	if w < 1 || h < 1 {
		t.Fatalf("paneContentSize(1, 1) = (%d, %d), want both >= 1 (floor)", w, h)
	}
}

func TestRightPaneStyleDiffersByState(t *testing.T) {
	styleFor := func(current screen, finished, hasErr bool) lipgloss.TerminalColor {
		m := Model{styles: newStyles(), current: current}
		if current == screenRunner {
			m.runner.finished = finished
			if hasErr {
				m.runner.exitErr = errProbe{}
			}
		}
		return m.rightPaneStyle().GetBorderTopForeground()
	}

	all := map[string]lipgloss.TerminalColor{
		"preview": styleFor(screenDashboard, false, false),
		"param":   styleFor(screenParamForm, false, false),
		"confirm": styleFor(screenConfirm, false, false),
		"running": styleFor(screenRunner, false, false),
		"success": styleFor(screenRunner, true, false),
		"failed":  styleFor(screenRunner, true, true),
	}
	seen := map[lipgloss.TerminalColor]string{}
	for name, color := range all {
		if other, ok := seen[color]; ok {
			t.Fatalf("expected distinct pane colors per state, but %q and %q share one", name, other)
		}
		seen[color] = name
	}
}

type errProbe struct{}

func (errProbe) Error() string { return "boom" }

func TestViewDashboardClusterRendersActionPreview(t *testing.T) {
	m := New(context.Background(), config.Paths{}, config.Settings{}, config.State{}, nil)
	m.width, m.height = 120, 32

	set := actions.ActionSet{Actions: []actions.Action{
		{ID: "a1", Name: "Test Aktion", Category: "Logs", Tool: actions.ToolADB, Command: "shell echo hi"},
	}}
	dash, _ := newDashboardScreen(context.Background(), nil, set, "SERIAL1", config.Settings{}, m.text)
	m.dashboard = dash
	leftW, _ := paneWidths(m.width)
	leftContentW, contentH := paneContentSize(leftW, bodyHeight(m.height))
	m.dashboard.actionList.SetSize(leftContentW, dashboardListHeight(contentH))
	m.current = screenDashboard

	out := m.View()

	if !strings.Contains(out, "Test Aktion") {
		t.Fatalf("expected the left pane's action list to show the action name, got:\n%s", out)
	}
	if !strings.Contains(out, m.text.RunHint) {
		t.Fatalf("expected the right pane's preview hint, got:\n%s", out)
	}
}

func TestViewDashboardClusterRendersParamFormAndConfirmAndRunner(t *testing.T) {
	m := New(context.Background(), config.Paths{}, config.Settings{}, config.State{}, nil)
	m.width, m.height = 120, 32
	m.dashboard.serial = "SERIAL1"

	action := actions.Action{ID: "a1", Name: "Param Aktion", Tool: actions.ToolADB, Command: "shell echo {x}",
		Params: []actions.Param{{Name: "x", Label: "X-Wert"}}}

	m.current = screenParamForm
	m.paramForm = newParamFormScreen(action)
	if out := m.View(); !strings.Contains(out, "X-Wert") {
		t.Fatalf("expected param form content in cluster view, got:\n%s", out)
	}

	m.current = screenConfirm
	m.confirm = newConfirmScreen(action, nil, m.text, m.huhTheme, m.rightPaneContentWidth())
	if out := m.View(); !strings.Contains(out, "Param Aktion") {
		t.Fatalf("expected confirm content in cluster view, got:\n%s", out)
	}

	m.current = screenRunner
	m.runner.action = action
	if out := m.View(); !strings.Contains(out, "Param Aktion") {
		t.Fatalf("expected runner content in cluster view, got:\n%s", out)
	}
}

func TestClampToBoxCapsLineCountAfterWrapping(t *testing.T) {
	// A single long line, once word-wrapped to a narrow width, naturally
	// turns into many lines - clampToBox must hard-cap that back down to
	// the requested height instead of letting the box grow taller than
	// its caller budgeted for.
	long := strings.Repeat("Befehl aeoeue ", 30)
	out := clampToBox(long, 15, 4)
	lines := strings.Split(out, "\n")
	if len(lines) != 4 {
		t.Fatalf("expected exactly 4 lines after clamping, got %d:\n%s", len(lines), out)
	}
	for i, l := range lines {
		if w := lipgloss.Width(l); w > 15 {
			t.Fatalf("line %d is %d wide, want <= 15: %q", i, w, l)
		}
	}
}

// TestRenderTwoPaneKeepsBothBoxesTheSameHeightEvenWithLongContent isolates
// renderTwoPane itself (no outer Model.View() safety net involved) to prove
// the pane-level fix actually does its job: a right pane whose content
// wraps to many lines must still render at exactly the same outer height as
// the left pane, borders intact - not just "fits the terminal somehow"
// (which the outer clampToTerminal alone could already guarantee, even if
// the two boxes ended up mismatched or a border got cut off).
func TestRenderTwoPaneKeepsBothBoxesTheSameHeightEvenWithLongContent(t *testing.T) {
	shortLeft := "Aktion 1\nAktion 2"
	longRight := "Befehl: " + strings.Repeat("sehrlangeswort ", 40)

	styles := newStyles()
	out := renderTwoPane(styles.PaneLeft, styles.PanePreview, shortLeft, longRight, 20, 30, 8)

	lines := strings.Split(out, "\n")
	wantLines := 8 // the outerHeight passed in
	if len(lines) != wantLines {
		t.Fatalf("expected exactly %d lines (both boxes same height), got %d:\n%s", wantLines, len(lines), out)
	}

	first, last := stripANSI(lines[0]), stripANSI(lines[len(lines)-1])
	if !strings.HasSuffix(strings.TrimRight(first, " "), "╮") {
		t.Fatalf("left/right top border missing or box heights mismatched, first line: %q", first)
	}
	if !strings.HasSuffix(strings.TrimRight(last, " "), "╯") {
		t.Fatalf("bottom border got cut off (this is exactly what lipgloss's MaxHeight would do) - last line: %q", last)
	}
}

// TestViewDashboardClusterNeverOverflowsOnLongContentOrNarrowResize is a
// regression test for the reported bug: a long "Befehl:" preview line, once
// word-wrapped to a narrower pane (e.g. after resizing the terminal
// smaller), used to grow the right pane taller than the left one and/or
// taller than the terminal itself - exactly the "layout breaks on resize"
// and "top of the screen isn't visible" symptoms. The full rendered screen
// must never exceed the terminal's reported width/height, at any size.
func TestViewDashboardClusterNeverOverflowsOnLongContentOrNarrowResize(t *testing.T) {
	longCommand := `shell "echo Modell: $(getprop ro.product.model); echo Hersteller: $(getprop ro.product.manufacturer); echo Android: $(getprop ro.build.version.release); echo SDK: $(getprop ro.build.version.sdk)"`

	set := actions.ActionSet{Actions: []actions.Action{
		{ID: "long", Name: "Sehr lange Befehlsvorschau", Category: "Geraet", Tool: actions.ToolADB, Command: longCommand},
	}}

	for _, size := range []struct{ w, h int }{
		{120, 32}, // normal
		{60, 20},  // resized narrower
		{40, 15},  // quite narrow
		{25, 10},  // extreme/minimal
	} {
		m := New(context.Background(), config.Paths{}, config.Settings{}, config.State{}, nil)
		m.width, m.height = size.w, size.h
		dash, _ := newDashboardScreen(context.Background(), nil, set, "SERIAL1", config.Settings{}, m.text)
		m.dashboard = dash
		leftW, _ := paneWidths(m.width)
		leftContentW, contentH := paneContentSize(leftW, bodyHeight(m.height))
		m.dashboard.actionList.SetSize(leftContentW, dashboardListHeight(contentH))
		m.current = screenDashboard

		out := m.View()
		lines := strings.Split(out, "\n")
		if len(lines) > size.h {
			t.Fatalf("at %dx%d: rendered %d lines, want <= %d (height budget broke: %d)", size.w, size.h, len(lines), size.h, contentH)
		}
		for i, l := range lines {
			if w := lipgloss.Width(l); w > size.w {
				t.Fatalf("at %dx%d: line %d is %d wide, want <= %d: %q", size.w, size.h, i, w, size.w, l)
			}
		}
	}
}

// TestViewNeverWritesToTheVeryLastRow is a regression test for a follow-up
// bug report: even when content fit within the reported terminal height
// exactly, many terminals (including Windows Terminal) still scroll as
// soon as something is written into the bottom-right cell (the classic
// "autowrap at the last row/column" behavior), which pushes the top of an
// otherwise correctly-sized frame out of view. Model.View() must therefore
// never use the very last row at all, leaving a one-line margin.
func TestViewNeverWritesToTheVeryLastRow(t *testing.T) {
	m := New(context.Background(), config.Paths{}, config.Settings{}, config.State{}, nil)
	m.width, m.height = 80, 24

	set := actions.ActionSet{Actions: []actions.Action{
		{ID: "a1", Name: "Test", Tool: actions.ToolADB, Command: "shell echo hi"},
	}}
	dash, _ := newDashboardScreen(context.Background(), nil, set, "SERIAL1", config.Settings{}, m.text)
	m.dashboard = dash
	m.current = screenDashboard

	out := m.View()
	lines := strings.Split(out, "\n")
	if len(lines) >= m.height {
		t.Fatalf("rendered %d lines for a %d-row terminal - must be < height to leave the last row untouched", len(lines), m.height)
	}
}

// bubbles' viewport cuts an over-wide line off instead of wrapping it, which
// hid the reason of a failed install ("Failure [INSTALL_FAILED_...]") that
// sits at the end of a long adb line. Runner output must wrap, whole.
func TestRunnerWrapsLongOutputLinesInsteadOfCuttingThem(t *testing.T) {
	long := "adb: failed to install /Users/someone/Downloads/WhatsApp_2.26.48.78_APKPure.apk: " +
		"Failure [INSTALL_FAILED_VERSION_DOWNGRADE: Downgrade detected: Update version code 2026048078 is older than current 2026048099]"

	for _, width := range []int{160, 100, 60} {
		m := New(context.Background(), config.Paths{}, config.Settings{}, config.State{}, nil)
		updated, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: 40})
		m = updated.(Model)
		m.current = screenRunner
		m.runner.action = actions.Action{Name: "Install APK"}
		m.runner.addLine("Performing Streamed Install")
		m.runner.addLine(long)
		m.runner.finished = true

		view := ansi.Strip(m.View())
		// Rows of the right pane are cut out of the framed screen; rejoin the
		// wrapped pieces and compare against the original text.
		var pane []string
		for _, l := range strings.Split(view, "\n") {
			if i := strings.LastIndex(l, "│ "); i >= 0 {
				pane = append(pane, strings.TrimRight(strings.TrimSuffix(strings.TrimRight(l[i+len("│ "):], " "), "│"), " "))
			}
		}
		flat := strings.Join(strings.Fields(strings.Join(pane, " ")), "")
		want := strings.Join(strings.Fields(long), "")
		if !strings.Contains(flat, want) {
			t.Errorf("width %d: the long line must show in full (wrapped), got:\n%s", width, view)
		}
		if !strings.Contains(view, "(2 lines of output)") {
			t.Errorf("width %d: wrapping must not change the line count, got:\n%s", width, view)
		}
	}
}

// A resize re-flows output that was already wrapped at the old width.
func TestRunnerRewrapsOnResize(t *testing.T) {
	long := strings.Repeat("word ", 40) + "END"
	m := New(context.Background(), config.Paths{}, config.Settings{}, config.State{}, nil)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 200, Height: 40})
	m = updated.(Model)
	m.current = screenRunner
	m.runner.addLine(long)
	wide := len(m.runner.wrapped[0])

	updated, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 40})
	m = updated.(Model)
	if got := strings.Count(m.runner.wrapped[0], "\n"); got < 2 {
		t.Fatalf("expected the line to re-wrap into several rows at the narrower width, got %d newlines (wide form was %d bytes)", got, wide)
	}
	if !strings.Contains(strings.Join(strings.Fields(m.runner.wrapped[0]), " "), "word END") {
		t.Fatalf("re-wrapping lost text: %q", m.runner.wrapped[0])
	}
}

// lipgloss's Style.Width includes the padding, so the two panes must be
// handed text width + padding: otherwise they render narrower than the
// terminal and every line exactly as wide as the text area the list/viewport
// were sized to gets wrapped a second time (the action list's "the" /
// "device" on rows of their own, a left pane taller than the right one,
// the footer pushed off the screen).
func TestRenderTwoPaneFillsItsOuterSizeAndDoesNotRewrapFullWidthLines(t *testing.T) {
	for _, size := range []struct{ w, h int }{{160, 36}, {120, 32}, {80, 24}} {
		st := newStyles()
		leftW, rightW := paneWidths(size.w)
		outerH := bodyHeight(size.h)
		leftTextW, _ := paneContentSize(leftW, outerH)
		rightTextW, _ := paneContentSize(rightW, outerH)

		left := strings.Repeat("l", leftTextW) + "\nnext"
		right := strings.Repeat("r", rightTextW) + "\nnext"
		out := renderTwoPane(st.PaneLeft, st.PanePreview, left, right, leftW, rightW, outerH)

		if got := lipgloss.Width(out); got != size.w {
			t.Errorf("%dx%d: panes are %d wide in total, want the terminal's %d", size.w, size.h, got, size.w)
		}
		if got := lipgloss.Height(out); got != outerH {
			t.Errorf("%dx%d: panes are %d rows tall, want %d", size.w, size.h, got, outerH)
		}
		rows := strings.Split(out, "\n")
		if !strings.Contains(rows[1], strings.Repeat("l", leftTextW)) || !strings.Contains(rows[1], strings.Repeat("r", rightTextW)) {
			t.Errorf("%dx%d: a line as wide as the text area must stay on one row, got %q", size.w, size.h, rows[1])
		}
		if !strings.Contains(rows[2], "next") {
			t.Errorf("%dx%d: the second line must follow directly (no second wrap), got %q", size.w, size.h, rows[2])
		}
	}
}
