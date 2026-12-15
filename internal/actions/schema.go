// Package actions implements the configuration-driven action system: a YAML
// file describes named operations ("Aktionen") that can be executed against
// a device via adb, scrcpy, or an arbitrary shell command.
package actions

// Tool identifies which underlying program an action's command is run with.
type Tool string

const (
	ToolADB    Tool = "adb"
	ToolScrcpy Tool = "scrcpy"
	ToolShell  Tool = "shell"
)

// ParamType says how the TUI collects a param's value.
type ParamType string

const (
	// ParamText (also the meaning of an empty Type) is free text typed into
	// an input field - the original and still default behavior.
	ParamText ParamType = "text"
	// ParamFile opens an interactive browser so the user picks an existing
	// file instead of typing/guessing its path.
	ParamFile ParamType = "file"
	// ParamDir is ParamFile's counterpart for an existing folder (e.g. a
	// download destination).
	ParamDir ParamType = "dir"
	// ParamPath accepts either: a file, or - with "s" - the folder currently
	// shown (e.g. what to pull from the device, where a whole folder is as
	// valid as a single file).
	ParamPath ParamType = "path"
	// ParamPackage lists the apps installed on the device so the user picks
	// one instead of typing its package name; the value is that package
	// name (e.g. "com.whatsapp"). It always looks at the device, whatever
	// the param's Location says.
	ParamPackage ParamType = "package"
)

// ParamLocation says which filesystem a file/dir/path param's browser looks
// at.
type ParamLocation string

const (
	// LocationPC (also the meaning of an empty Location) browses this
	// computer.
	LocationPC ParamLocation = "pc"
	// LocationDevice browses the selected Android device, listing folders
	// over adb.
	LocationDevice ParamLocation = "device"
)

// Param describes a single user-supplied value an action's command can
// reference as "{name}".
type Param struct {
	Name    string `yaml:"name" validate:"required,alphanum"`
	Label   string `yaml:"label"`
	Default string `yaml:"default"`
	// Type selects how the value is collected: "" / "text" (default) is a
	// plain text field, "file" / "dir" / "path" an interactive browser for
	// an existing file / folder / either.
	Type ParamType `yaml:"type,omitempty"`
	// Location is where such a browser looks: "" / "pc" (default) this
	// computer, "device" the selected Android device. Ignored for text.
	Location ParamLocation `yaml:"location,omitempty"`
	// Extensions restricts which files the browser accepts to those with one
	// of these suffixes (e.g. [".apk"]), matched case-insensitively. Empty
	// allows every file. Ignored for text and dir.
	Extensions []string `yaml:"extensions,omitempty"`
}

// IsPicker reports whether the TUI collects this param through a file/folder
// browser rather than a text field.
func (p Param) IsPicker() bool {
	return p.Type == ParamFile || p.Type == ParamDir || p.Type == ParamPath || p.Type == ParamPackage
}

// OnDevice reports whether this param's browser looks at the Android device
// rather than this computer.
func (p Param) OnDevice() bool {
	return p.IsPicker() && (p.Location == LocationDevice || p.Type == ParamPackage)
}

// AllowsFiles / AllowsDirs say what the browser may pick: files, folders, or
// (for "path") both.
func (p Param) AllowsFiles() bool { return p.Type == ParamFile || p.Type == ParamPath }
func (p Param) AllowsDirs() bool  { return p.Type == ParamDir || p.Type == ParamPath }

// Action is one entry in actions.yaml.
type Action struct {
	ID          string `yaml:"id" validate:"required"`
	Name        string `yaml:"name" validate:"required"`
	Description string `yaml:"description"`
	Category    string `yaml:"category"`
	Tool        Tool   `yaml:"tool" validate:"required,oneof=adb scrcpy shell"`
	// Command may be empty for tool=scrcpy (use pure defaults) and tool=adb
	// (bare invocation), but is required for tool=shell - enforced in the
	// loader rather than via a struct tag since it depends on Tool's value.
	Command string  `yaml:"command"`
	Params  []Param `yaml:"params"`
	Confirm bool    `yaml:"confirm"`
	// Interactive marks actions that need a real, foreground terminal
	// (e.g. a bare "adb shell" session) instead of streamed/captured
	// output. The TUI hands these off via tea.ExecProcess.
	Interactive bool `yaml:"interactive"`
	// Format hints how the TUI should highlight streamed output instead of
	// showing it as flat, undifferentiated text: "" (default) shows raw
	// lines unchanged; "logcat" colors each line by its priority level;
	// "keyvalue" bolds the label in "key: value"/"key=value" lines (e.g.
	// dumpsys output); "packages" highlights `pm list packages` entries.
	// See internal/output for the actual line classification.
	Format string `yaml:"format" validate:"omitempty,oneof=logcat keyvalue packages"`
	// LivePreview marks quick, side-effect-free read actions (battery
	// status, device info, ...) that the TUI may run automatically just
	// because the user highlighted them in the list, showing the result
	// right away instead of requiring an explicit enter. See
	// LivePreviewEligible for the safety constraints this is subject to.
	LivePreview bool `yaml:"live_preview"`
}

// LivePreviewEligible reports whether this action may be auto-run for a
// live preview merely by being highlighted, with no explicit confirmation.
// That's only ever safe for simple, side-effect-free reads, so it's ignored
// - regardless of the LivePreview flag - for anything that needs user
// input, a destructive-action confirmation, a foreground terminal, or that
// launches scrcpy (which must never open just because the cursor moved
// past it).
func (a Action) LivePreviewEligible() bool {
	return a.LivePreview && len(a.Params) == 0 && !a.Confirm && !a.Interactive && a.Tool != ToolScrcpy
}

// InvalidAction records why a raw YAML entry was rejected.
type InvalidAction struct {
	ID     string
	Reason string
}

// ActionSet is the result of loading actions.yaml: the valid actions plus a
// record of anything that failed validation (so one bad entry never takes
// down the whole file).
type ActionSet struct {
	Actions []Action
	Invalid []InvalidAction
}

// ByCategory groups the valid actions by their Category field (actions with
// no category are grouped under "General"), preserving file order within
// each group.
func (s ActionSet) ByCategory() []CategoryGroup {
	order := []string{}
	groups := map[string][]Action{}
	for _, a := range s.Actions {
		cat := a.Category
		if cat == "" {
			cat = "General"
		}
		if _, ok := groups[cat]; !ok {
			order = append(order, cat)
		}
		groups[cat] = append(groups[cat], a)
	}
	result := make([]CategoryGroup, 0, len(order))
	for _, cat := range order {
		result = append(result, CategoryGroup{Category: cat, Actions: groups[cat]})
	}
	return result
}

// CategoryGroup is a set of actions sharing the same Category.
type CategoryGroup struct {
	Category string
	Actions  []Action
}

// Find returns the action with the given ID, if any.
func (s ActionSet) Find(id string) (Action, bool) {
	for _, a := range s.Actions {
		if a.ID == id {
			return a, true
		}
	}
	return Action{}, false
}
