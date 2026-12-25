package pipelines

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// What the pipeline-bug workflow of a clone watches.
const (
	WatchNone       = "none"       // no pipeline, nothing to watch
	WatchMissing    = "missing"    // pipelines, but no pipeline-bug workflow
	WatchUnreadable = "unreadable" // no watched names found in it
	WatchOK         = "ok"
)

var (
	// notWatched are workflows that are not pipelines.
	notWatched = []string{"pipeline-bug", "implement", "board-move", "implement-issues"}
	// errNoWatch marks a pipeline-bug workflow that names no workflow.
	errNoWatch = errors.New("no workflow_run.workflows")
)

// Watched checks a clone's pipeline-bug workflow against its other workflow
// files, and returns the names of the pipelines it does not watch.
func Watched(dir string) (state string, unwatched []string) {
	folder := filepath.Join(dir, ".github", "workflows")
	entries, err := os.ReadDir(folder)
	if err != nil && !os.IsNotExist(err) {
		return WatchUnreadable, nil
	}
	var names, watched []string
	found := false
	var watchErr error
	for _, e := range entries {
		file := ymlSuffixRe.ReplaceAllString(e.Name(), "")
		if e.IsDir() || file == e.Name() || (slices.Contains(notWatched, file) && file != "pipeline-bug") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(folder, e.Name()))
		if file == "pipeline-bug" {
			found = true
			if err == nil {
				watched, err = watchedNames(data)
			}
			watchErr = err
			continue
		}
		if err != nil {
			continue
		}
		if name, ok := pipelineName(e.Name(), data); ok {
			names = append(names, name)
		}
	}
	switch {
	case !found && len(names) == 0:
		return WatchNone, nil
	case !found:
		return WatchMissing, nil
	case watchErr != nil:
		return WatchUnreadable, nil
	}
	for _, n := range names {
		if !slices.Contains(watched, n) {
			unwatched = append(unwatched, n)
		}
	}
	return WatchOK, unwatched
}

// ToWatch lists the names a pipeline-bug workflow of the clone at dir must
// watch, by Watched's rules; none when the clone has no pipeline. A workflow
// file that cannot be read is an error.
func ToWatch(dir string) ([]string, error) {
	folder := filepath.Join(dir, ".github", "workflows")
	entries, err := os.ReadDir(folder)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		file := ymlSuffixRe.ReplaceAllString(e.Name(), "")
		if e.IsDir() || file == e.Name() || slices.Contains(notWatched, file) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(folder, e.Name()))
		if err != nil {
			return nil, err
		}
		if name, ok := pipelineName(e.Name(), data); ok && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names, nil
}

// pipelineName is the name GitHub gives the workflow in file, its path when
// data names none; ok is false for one that never runs on its own.
func pipelineName(file string, data []byte) (name string, ok bool) {
	var doc struct {
		Name string `yaml:"name"`
	}
	// A file that cannot be parsed still is a pipeline, named by its path.
	_ = yaml.Unmarshal(data, &doc)
	if onlyCalled(data) {
		return "", false
	}
	if doc.Name == "" {
		doc.Name = ".github/workflows/" + file
	}
	return doc.Name, true
}

// onlyCalled reports a workflow whose one trigger is workflow_call: it never
// runs on its own.
func onlyCalled(data []byte) bool {
	names, _, err := triggerNames(data)
	return err == nil && len(names) == 1 && names[0] == "workflow_call"
}

func watchedNames(data []byte) ([]string, error) {
	var doc struct {
		On struct {
			WorkflowRun struct {
				Workflows yaml.Node `yaml:"workflows"`
			} `yaml:"workflow_run"`
		} `yaml:"on"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	var names []string
	switch node := doc.On.WorkflowRun.Workflows; node.Kind {
	case yaml.ScalarNode:
		names = []string{node.Value}
	case yaml.SequenceNode:
		if err := node.Decode(&names); err != nil {
			return nil, err
		}
	}
	names = slices.DeleteFunc(names, func(n string) bool { return strings.TrimSpace(n) == "" })
	if len(names) == 0 {
		return nil, errNoWatch
	}
	return names, nil
}
