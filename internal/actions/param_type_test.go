package actions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func findParam(t *testing.T, set ActionSet, actionID, param string) Param {
	t.Helper()
	a, ok := set.Find(actionID)
	if !ok {
		t.Fatalf("action %q not loaded", actionID)
	}
	for _, p := range a.Params {
		if p.Name == param {
			return p
		}
	}
	t.Fatalf("action %q has no param %q", actionID, param)
	return Param{}
}

func loadYAML(t *testing.T, content string) ActionSet {
	t.Helper()
	path := filepath.Join(t.TempDir(), "actions.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	set, err := Load(path, DefaultActionsYAML)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return set
}

func TestDefaultActionsUseFileAndFolderBrowsers(t *testing.T) {
	set := loadYAML(t, string(DefaultActionsYAML))
	if len(set.Invalid) != 0 {
		t.Fatalf("default actions must all be valid, got %v", set.Invalid)
	}

	apk := findParam(t, set, "apps-install", "apk_path")
	if apk.Type != ParamFile || len(apk.Extensions) != 1 || apk.Extensions[0] != ".apk" {
		t.Errorf("Install APK's apk_path should be a file browser limited to .apk, got %+v", apk)
	}
	if p := findParam(t, set, "file-push", "local_path"); p.Type != ParamFile {
		t.Errorf("Push File's local_path should be a file browser, got %+v", p)
	}
	if p := findParam(t, set, "file-pull", "local_path"); p.Type != ParamDir {
		t.Errorf("Pull File's destination should be a folder browser, got %+v", p)
	}
	// Paths on the *device* can't be browsed from here and must stay text.
	if p := findParam(t, set, "file-pull", "remote_path"); p.IsPicker() {
		t.Errorf("a device path must stay a text field, got %+v", p)
	}
	if p := findParam(t, set, "apps-uninstall", "package"); p.IsPicker() {
		t.Errorf("a package name must stay a text field, got %+v", p)
	}
}

func TestLoadRejectsUnknownParamType(t *testing.T) {
	set := loadYAML(t, `
- id: typo
  name: "Typo"
  tool: adb
  command: 'install "{p}"'
  params:
    - name: p
      type: flie
- id: fine
  name: "Fine"
  tool: adb
  command: 'install "{p}"'
  params:
    - name: p
      type: file
`)
	if len(set.Actions) != 1 || set.Actions[0].ID != "fine" {
		t.Fatalf("expected only the valid action to load, got %+v", set.Actions)
	}
	if len(set.Invalid) != 1 || !strings.Contains(set.Invalid[0].Reason, "flie") {
		t.Fatalf("expected the typo'd type to be reported, got %+v", set.Invalid)
	}
}

// An actions.yaml seeded before a built-in param gained its "type" must still
// get the file browser - the seed is only ever written once.
func TestLoadUpgradesBuiltinParamsFromAnOlderActionsYAML(t *testing.T) {
	set := loadYAML(t, `
- id: apps-install
  name: "Install APK"
  category: Apps
  tool: adb
  command: 'install -r "{apk_path}"'
  params:
    - name: apk_path
      label: "Path to the APK file"
      default: ""
- id: file-pull
  name: "Pull File from Device"
  tool: adb
  command: 'pull "{remote_path}" "{local_path}"'
  params:
    - name: remote_path
      default: "/sdcard/Download/"
    - name: local_path
      default: "."
`)
	apk := findParam(t, set, "apps-install", "apk_path")
	if apk.Type != ParamFile || len(apk.Extensions) != 1 || apk.Extensions[0] != ".apk" {
		t.Errorf("expected the old Install APK entry to inherit the file browser, got %+v", apk)
	}
	if p := findParam(t, set, "file-pull", "local_path"); p.Type != ParamDir {
		t.Errorf("expected the old Pull File destination to inherit the folder browser, got %+v", p)
	}
	if p := findParam(t, set, "file-pull", "remote_path"); p.Type != "" {
		t.Errorf("a text param must not gain a type, got %+v", p)
	}
	// What the user wrote is otherwise untouched.
	if p := findParam(t, set, "apps-install", "apk_path"); p.Label != "Path to the APK file" {
		t.Errorf("label changed: %+v", p)
	}
}

func TestLoadKeepsExplicitTextTypeOnBuiltinParam(t *testing.T) {
	set := loadYAML(t, `
- id: apps-install
  name: "Install APK"
  tool: adb
  command: 'install -r "{apk_path}"'
  params:
    - name: apk_path
      type: text
`)
	if p := findParam(t, set, "apps-install", "apk_path"); p.Type != ParamText || p.IsPicker() {
		t.Fatalf("an explicit type: text is a deliberate choice and must be kept, got %+v", p)
	}
}

func TestLoadNeverTouchesUserDefinedActions(t *testing.T) {
	// Same param name as a built-in's, but a different action ID.
	set := loadYAML(t, `
- id: my-install
  name: "My install"
  tool: adb
  command: 'install -r "{apk_path}"'
  params:
    - name: apk_path
`)
	if p := findParam(t, set, "my-install", "apk_path"); p.Type != "" || len(p.Extensions) != 0 {
		t.Fatalf("user-defined actions must keep exactly what they declare, got %+v", p)
	}
}

func TestSavedActionsOmitDefaultParamType(t *testing.T) {
	path := filepath.Join(t.TempDir(), "actions.yaml")
	err := Save(path, []Action{{
		ID: "a", Name: "A", Tool: ToolADB, Command: "shell echo {x}",
		Params: []Param{{Name: "x", Label: "X"}},
	}, {
		ID: "b", Name: "B", Tool: ToolADB, Command: `install "{f}"`,
		Params: []Param{{Name: "f", Type: ParamFile, Extensions: []string{".apk"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	out := string(data)
	if strings.Count(out, "type:") != 1 || strings.Count(out, "extensions:") != 1 {
		t.Fatalf("only the file param should carry type/extensions, got:\n%s", out)
	}

	set, err := Load(path, DefaultActionsYAML)
	if err != nil {
		t.Fatal(err)
	}
	if p := findParam(t, set, "b", "f"); p.Type != ParamFile || p.Extensions[0] != ".apk" {
		t.Fatalf("round-trip lost the param type: %+v", p)
	}
}

func TestParamIsPicker(t *testing.T) {
	for typ, want := range map[ParamType]bool{"": false, ParamText: false, ParamFile: true, ParamDir: true} {
		if got := (Param{Type: typ}).IsPicker(); got != want {
			t.Errorf("IsPicker(%q) = %v, want %v", typ, got, want)
		}
	}
}
