package ticketstatus

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Status sources, as in the plugin's `statusSource` setting.
const (
	SourceAuto   = "auto"
	SourceBoard  = "board"
	SourceLabels = "labels"
)

// Plugin defaults for the roles that have one (config/defaults.json of the
// optivem plugin); inAcceptance and inQa have none.
const (
	defaultReady = "Ready"
	defaultDone  = "Done"
)

// Statuses holds the status names the acceptance pipeline moves tickets
// between. InQa is optional: empty means a passing run goes straight to Done.
type Statuses struct {
	Ready        string
	InAcceptance string
	InQa         string
	Done         string
	StatusSource string
}

type settingsFile struct {
	StatusSource string `json:"statusSource"`
	Statuses     struct {
		Ready        string `json:"ready"`
		InAcceptance string `json:"inAcceptance"`
		InQa         string `json:"inQa"`
		Done         string `json:"done"`
	} `json:"statuses"`
}

// LoadStatuses reads <repoRoot>/.claude/optivem.json. ready and done fall back
// to the plugin's defaults ("Ready", "Done") when absent; inAcceptance has no
// default and is required, because this pipeline is what moves tickets there.
// A missing or malformed file, a missing inAcceptance or an unknown
// statusSource is an error: never a silent default.
func LoadStatuses(repoRoot string) (Statuses, error) {
	path := filepath.Join(repoRoot, ".claude", "optivem.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return Statuses{}, fmt.Errorf("ticketstatus: read %s: %w (the repo needs .claude/optivem.json with statuses.inAcceptance)", path, err)
	}
	var f settingsFile
	if err := json.Unmarshal(data, &f); err != nil {
		return Statuses{}, fmt.Errorf("ticketstatus: parse %s: %w", path, err)
	}
	for name, v := range map[string]string{"ready": f.Statuses.Ready, "inAcceptance": f.Statuses.InAcceptance, "inQa": f.Statuses.InQa, "done": f.Statuses.Done} {
		if v != "" && strings.TrimSpace(v) == "" {
			return Statuses{}, fmt.Errorf("ticketstatus: %s: statuses.%s is whitespace-only", path, name)
		}
	}
	s := Statuses{
		Ready:        f.Statuses.Ready,
		InAcceptance: f.Statuses.InAcceptance,
		InQa:         f.Statuses.InQa,
		Done:         f.Statuses.Done,
		StatusSource: f.StatusSource,
	}
	if s.Ready == "" {
		s.Ready = defaultReady
	}
	if s.Done == "" {
		s.Done = defaultDone
	}
	if s.InAcceptance == "" {
		return Statuses{}, fmt.Errorf("ticketstatus: %s: statuses.inAcceptance is required (e.g. \"In Acceptance\")", path)
	}
	switch s.StatusSource {
	case "":
		s.StatusSource = SourceAuto
	case SourceAuto, SourceBoard, SourceLabels:
	default:
		return Statuses{}, fmt.Errorf("ticketstatus: %s: statusSource %q must be auto, board or labels", path, s.StatusSource)
	}
	return s, nil
}
