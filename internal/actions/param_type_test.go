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
	if apk.Type != ParamFile || apk.OnDevice() || len(apk.Extensions) != 1 || apk.Extensions[0] != ".apk" {
		t.Errorf("Install APK's apk_path should be a PC file browser limited to .apk, got %+v", apk)
	}
	// Pushing a whole folder is as valid as a single file.
	if p := findParam(t, set, "file-push", "local_path"); p.Type != ParamPath || p.OnDevice() {
		t.Errorf("Push File's local_path should be a PC file-or-folder browser, got %+v", p)
	}
	if p := findParam(t, set, "file-push", "remote_path"); p.Type != ParamDir || !p.OnDevice() {
		t.Errorf("Push File's destination should be a device folder browser, got %+v", p)
	}
	// ...and so is pulling one (the default, /sdcard/Download/, is a folder).
	if p := findParam(t, set, "file-pull", "remote_path"); p.Type != ParamPath || !p.OnDevice() {
		t.Errorf("Pull File's source should be a device file-or-folder browser, got %+v", p)
	}
	if p := findParam(t, set, "file-pull", "local_path"); p.Type != ParamDir || p.OnDevice() {
		t.Errorf("Pull File's destination should be a PC folder browser, got %+v", p)
	}
	// Uninstalling and resetting an app pick it from the device's app list
	// (and the picker never needs a Location - it only ever looks at the device).
	for _, c := range [][2]string{{"apps-uninstall", "package"}, {"apps-clear-data", "package"}} {
		if p := findParam(t, set, c[0], c[1]); p.Type != ParamPackage || !p.IsPicker() || !p.OnDevice() || p.AllowsFiles() || p.AllowsDirs() {
			t.Errorf("%s.%s should be an app picker on the device, got %+v", c[0], c[1], p)
		}
	}
	// Things that aren't paths must stay text.
	for _, c := range [][2]string{{"wifi-adb-connect", "ip"}, {"port-forward", "local_port"}} {
		if p := findParam(t, set, c[0], c[1]); p.IsPicker() {
			t.Errorf("%s.%s must stay a text field, got %+v", c[0], c[1], p)
		}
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
	// The device-side param inherits both its type and its location.
	if p := findParam(t, set, "file-pull", "remote_path"); p.Type != ParamPath || !p.OnDevice() {
		t.Errorf("expected the old Pull File source to inherit the device browser, got %+v", p)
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

func TestLoadRejectsUnknownParamLocation(t *testing.T) {
	set := loadYAML(t, `
- id: typo
  name: "Typo"
  tool: adb
  command: 'pull "{p}"'
  params:
    - name: p
      type: file
      location: phone
`)
	if len(set.Actions) != 0 || len(set.Invalid) != 1 || !strings.Contains(set.Invalid[0].Reason, "phone") {
		t.Fatalf("expected the unknown location to be reported, got actions=%v invalid=%v", set.Actions, set.Invalid)
	}
}

func TestLoadKeepsAnExplicitLocationOnBuiltinParam(t *testing.T) {
	set := loadYAML(t, `
- id: file-pull
  name: "Pull"
  tool: adb
  command: 'pull "{remote_path}" .'
  params:
    - name: remote_path
      type: file
      location: pc
`)
	// Inherits nothing: the user already declared a type.
	if p := findParam(t, set, "file-pull", "remote_path"); p.Type != ParamFile || p.OnDevice() {
		t.Fatalf("a param that declares its own type must be left alone, got %+v", p)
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
	}, {
		ID: "c", Name: "C", Tool: ToolADB, Command: `pull "{r}"`,
		Params: []Param{{Name: "r", Type: ParamPath, Location: LocationDevice}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	out := string(data)
	if strings.Count(out, "type:") != 2 || strings.Count(out, "extensions:") != 1 || strings.Count(out, "location:") != 1 {
		t.Fatalf("only the browser params should carry type/location/extensions, got:\n%s", out)
	}

	set, err := Load(path, DefaultActionsYAML)
	if err != nil {
		t.Fatal(err)
	}
	if p := findParam(t, set, "b", "f"); p.Type != ParamFile || p.Extensions[0] != ".apk" {
		t.Fatalf("round-trip lost the param type: %+v", p)
	}
	if p := findParam(t, set, "c", "r"); p.Type != ParamPath || !p.OnDevice() {
		t.Fatalf("round-trip lost the param location: %+v", p)
	}
}

func TestParamIsPickerAndWhatItAllows(t *testing.T) {
	for _, tc := range []struct {
		typ                    ParamType
		picker, files, folders bool
	}{
		{"", false, false, false},
		{ParamText, false, false, false},
		{ParamFile, true, true, false},
		{ParamDir, true, false, true},
		{ParamPath, true, true, true},
	} {
		p := Param{Type: tc.typ}
		if p.IsPicker() != tc.picker || p.AllowsFiles() != tc.files || p.AllowsDirs() != tc.folders {
			t.Errorf("%q: IsPicker=%v AllowsFiles=%v AllowsDirs=%v, want %v %v %v", tc.typ, p.IsPicker(), p.AllowsFiles(), p.AllowsDirs(), tc.picker, tc.files, tc.folders)
		}
	}
}

func TestParamOnDeviceNeedsABrowserType(t *testing.T) {
	if (Param{Type: ParamText, Location: LocationDevice}).OnDevice() || (Param{Location: LocationDevice}).OnDevice() {
		t.Error("a text param has no browser, so its location is irrelevant")
	}
	if !(Param{Type: ParamDir, Location: LocationDevice}).OnDevice() {
		t.Error("a dir param with location device browses the device")
	}
	if (Param{Type: ParamDir}).OnDevice() || (Param{Type: ParamDir, Location: LocationPC}).OnDevice() {
		t.Error("the default location is this PC")
	}
}

// An actions.yaml seeded before Uninstall App / Clear App Data got their app
// picker (the seed is only ever written once) must still get it.
func TestLoadUpgradesOldUninstallAndClearDataToTheAppPicker(t *testing.T) {
	set := loadYAML(t, `
- id: apps-uninstall
  name: "Uninstall App"
  tool: adb
  command: 'uninstall {package}'
  params:
    - name: package
      label: "Package name"
      default: ""
  confirm: true
- id: apps-clear-data
  name: "Clear App Data"
  tool: adb
  command: 'shell pm clear {package}'
  params:
    - name: package
      label: "Package name"
      type: text
  confirm: true
`)
	if p := findParam(t, set, "apps-uninstall", "package"); p.Type != ParamPackage {
		t.Errorf("expected the old Uninstall App entry to inherit the app picker, got %+v", p)
	}
	// An explicit "type: text" is a deliberate choice and stays.
	if p := findParam(t, set, "apps-clear-data", "package"); p.Type != ParamText {
		t.Errorf("an explicit text type must be kept, got %+v", p)
	}
}

func TestLoadAcceptsThePackageParamType(t *testing.T) {
	set := loadYAML(t, `
- id: force-stop
  name: "Force stop"
  tool: adb
  command: 'shell am force-stop {pkg}'
  params:
    - name: pkg
      type: package
`)
	if len(set.Invalid) != 0 || len(set.Actions) != 1 {
		t.Fatalf("a package param must be valid, got actions=%d invalid=%+v", len(set.Actions), set.Invalid)
	}
	if p := findParam(t, set, "force-stop", "pkg"); p.Type != ParamPackage {
		t.Errorf("got %+v", p)
	}
}
