package cloudsetup

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// SystemFlag names the system a cloud command works on, instead of the menu.
const SystemFlag = "--system"

// settingsFile is the file that marks a repo as set up for the cloud.
const settingsFile = "cloud.yaml"

// System is one system a cloud command can work on: a repo, named by its folder.
type System struct {
	Name string
	Dir  string
}

// SystemOf returns the system of the repo at dir.
func SystemOf(dir string) System {
	return System{Name: filepath.Base(dir), Dir: dir}
}

// SystemsWithSettings returns the systems of the repos that have a
// cloud.yaml, sorted by name. A repo whose cloud.yaml cannot be checked is an
// error, never left out silently.
func SystemsWithSettings(repos []string) ([]System, error) {
	var out []System
	for _, repo := range repos {
		_, err := os.Stat(filepath.Join(repo, settingsFile))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("check %s of %s: %w", settingsFile, repo, err)
		}
		out = append(out, SystemOf(repo))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// SplitSystemFlag takes --system <name> (or --system=<name>) out of args and
// returns the name ("" without the flag) and the arguments left for the
// script. Arguments after "--" are left as they are.
func SplitSystemFlag(args []string) (name string, rest []string, err error) {
	seen := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return name, append(rest, args[i:]...), nil
		}
		value, joined := strings.CutPrefix(a, SystemFlag+"=")
		if !joined && a != SystemFlag {
			rest = append(rest, a)
			continue
		}
		if !joined && i+1 < len(args) {
			i++
			value = args[i]
		}
		if value == "" || strings.HasPrefix(value, "-") {
			return "", nil, fmt.Errorf("%s needs a system name", SystemFlag)
		}
		if seen {
			return "", nil, fmt.Errorf("%s is given twice: name one system", SystemFlag)
		}
		name, seen = value, true
	}
	return name, rest, nil
}

// SelectOptions is one choice of the system a cloud command works on.
type SelectOptions struct {
	// Command is setup, teardown or domains, named in the question.
	Command string
	// Systems are the systems offered.
	Systems []System
	// Name is the value of --system, "" without the flag.
	Name string
	// Interactive is true when In is a terminal that can answer.
	Interactive bool
	In          io.Reader
	Out         io.Writer
}

// SelectSystem returns the system named by --system, else asks for one. No
// system is preselected: an empty answer, an unknown one, or no terminal
// without the flag is an error.
func SelectSystem(o SelectOptions) (System, error) {
	names := make([]string, len(o.Systems))
	for i, s := range o.Systems {
		names[i] = s.Name
	}
	offered := strings.Join(names, ", ")
	if o.Name != "" {
		return systemNamed(o.Systems, o.Name, offered)
	}
	if !o.Interactive {
		return System{}, fmt.Errorf("there is no terminal to ask which system to work on: pass %s <name> (one of: %s)", SystemFlag, offered)
	}
	fmt.Fprintf(o.Out, "Which system should gh optivem cloud %s work on?\n", o.Command)
	for i, s := range o.Systems {
		fmt.Fprintf(o.Out, "  %d) %s  (%s)\n", i+1, s.Name, s.Dir)
	}
	fmt.Fprint(o.Out, "System (number or name, no default): ")
	answer, err := readLine(o.In)
	if err != nil {
		return System{}, fmt.Errorf("read the system: %w", err)
	}
	if answer == "" {
		return System{}, fmt.Errorf("no system selected, so nothing was run: answer with a number or a name, or pass %s <name>", SystemFlag)
	}
	if n, err := strconv.Atoi(answer); err == nil && n >= 1 && n <= len(o.Systems) {
		return o.Systems[n-1], nil
	}
	return systemNamed(o.Systems, answer, offered)
}

// systemNamed returns the one system of systems called name.
func systemNamed(systems []System, name, offered string) (System, error) {
	var found []System
	for _, s := range systems {
		if s.Name == name {
			found = append(found, s)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return System{}, fmt.Errorf("unknown system %q (one of: %s; a workspace repo is offered when it has a %s)", name, offered, settingsFile)
	}
	return System{}, fmt.Errorf("system %q is ambiguous: %s and %s are both called that; rename one folder", name, found[0].Dir, found[1].Dir)
}

// readLine reads one line a byte at a time, so nothing typed after it is taken
// from the script that reads the same input next.
func readLine(r io.Reader) (string, error) {
	var line strings.Builder
	b := make([]byte, 1)
	for {
		n, err := r.Read(b)
		if n > 0 {
			if b[0] == '\n' {
				break
			}
			line.WriteByte(b[0])
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return strings.TrimSpace(line.String()), nil
}
