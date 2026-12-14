package main

import (
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/assets"
)

// promptInlineCommandRe matches a `gh optivem ...` command in a runtime agent
// prompt: an inline code span, or a line of a code block that starts with it.
var (
	promptInlineCommandRe = regexp.MustCompile("`(gh optivem [^`]*)`")
	promptWordRe          = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// promptCommands returns every `gh optivem ...` command the runtime agent
// prompts name, keyed by "<file>:<line>".
func promptCommands(t *testing.T) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := fs.WalkDir(assets.FS, "runtime", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".md") {
			return err
		}
		data, err := fs.ReadFile(assets.FS, path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			key := func(n int) string { return path + ":" + strconv.Itoa(i+1) + "#" + strconv.Itoa(n) }
			for n, m := range promptInlineCommandRe.FindAllStringSubmatch(line, -1) {
				found[key(n)] = m[1]
			}
			if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "gh optivem ") {
				found[key(99)] = trimmed
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk runtime prompts: %v", err)
	}
	return found
}

// checkPromptCommand resolves a `gh optivem ...` command against the real
// command tree: every leading word must name a subcommand the resolved command
// accepts, and every `--flag` must be one the resolved command knows.
func checkPromptCommand(command string) string {
	tokens := strings.Fields(command)[2:]
	var words []string
	i := 0
	for ; i < len(tokens) && promptWordRe.MatchString(tokens[i]); i++ {
		words = append(words, tokens[i])
	}
	if len(words) == 0 {
		return ""
	}
	root := newRootCmd()
	cmd, rest, err := root.Find(words)
	if err != nil {
		return err.Error()
	}
	if len(rest) > 0 {
		if cmd.HasSubCommands() {
			return "unknown command " + strings.Join(rest, " ") + " for " + cmd.CommandPath()
		}
		if err := cmd.ValidateArgs(rest); err != nil {
			return cmd.CommandPath() + ": " + err.Error()
		}
	}
	for _, tok := range tokens[i:] {
		if !strings.HasPrefix(tok, "--") {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimPrefix(tok, "--"), "=")
		if !promptWordRe.MatchString(name) {
			continue
		}
		if cmd.Flag(name) == nil {
			return "unknown flag --" + name + " for " + cmd.CommandPath()
		}
	}
	return ""
}

// TestRuntimePromptCommandsParse checks that every `gh optivem ...` command a
// runtime agent prompt tells an agent to run names a real command and real
// flags, so an agent never gets an instruction that cannot run.
func TestRuntimePromptCommandsParse(t *testing.T) {
	cmds := promptCommands(t)
	if len(cmds) == 0 {
		t.Fatal("found no gh optivem commands in the runtime prompts")
	}
	for where, command := range cmds {
		if problem := checkPromptCommand(command); problem != "" {
			t.Errorf("%s: %q: %s", where, command, problem)
		}
	}
}

func TestCheckPromptCommand_RejectsUnknownCommandAndFlag(t *testing.T) {
	for _, bad := range []string{
		"gh optivem test run --suite=acceptance-api",
		"gh optivem system-test run --no-such-flag",
		"gh optivem no-such-noun",
	} {
		if checkPromptCommand(bad) == "" {
			t.Errorf("checkPromptCommand(%q) accepted a command that does not parse", bad)
		}
	}
	if problem := checkPromptCommand("gh optivem system-test run --suite acceptance-api --test a,b"); problem != "" {
		t.Errorf("valid command rejected: %s", problem)
	}
}
