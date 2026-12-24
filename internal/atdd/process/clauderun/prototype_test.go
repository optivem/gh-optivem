package clauderun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// implementerOpts is a system-implementer dispatch with its real flow scope, in
// a repo that has docs/prototype or not (optivem/gh-optivem#616).
func implementerOpts(t *testing.T, channel string, prototype bool) Options {
	t.Helper()
	eng, err := process.Load()
	if err != nil {
		t.Fatal(err)
	}
	read, write, ok := eng.Scope("implement-system")
	if !ok {
		t.Fatal("implement-system declares no scope")
	}
	opts := renderMatrixOpts(projectconfig.ArchMonolith, "system", channel)
	opts.Agent = "system-implementer"
	opts.ScopeRead, opts.ScopeWrite = read, write
	opts.RepoPath = repoWithPrototype(t, prototype)
	return opts
}

func repoWithPrototype(t *testing.T, prototype bool) string {
	t.Helper()
	root := t.TempDir()
	if prototype {
		if err := os.MkdirAll(filepath.Join(root, "docs", "prototype"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func mustRender(t *testing.T, opts Options) string {
	t.Helper()
	prompt, err := renderPrompt(opts)
	if err != nil {
		t.Fatal(err)
	}
	if left := findUnfilledPlaceholders(prompt); len(left) > 0 {
		t.Errorf("unfilled placeholders: %v", left)
	}
	if strings.Contains(prompt, "<!-- ") {
		t.Error("the prompt leaks a section marker")
	}
	return prompt
}

func TestPrototype_SystemImplementerReadsThemOnlyForTheUI(t *testing.T) {
	for name, c := range map[string]struct {
		channel   string
		prototype bool
		want      bool
	}{
		"ui":                         {"ui", true, true},
		"autonomous session, api+ui": {"api, ui", true, true},
		"api":                        {"api", true, false},
		"no channel":                 {"", true, false},
		"ui without prototype":       {"ui", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			prompt := mustRender(t, implementerOpts(t, c.channel, c.prototype))
			readable, modifiable, ok := strings.Cut(prompt, "You may **modify** files under these paths:")
			if !ok {
				t.Fatal("the prompt has no modify list")
			}
			modifiable, _, _ = strings.Cut(modifiable, "requires a `scope_exception` block")
			if got := strings.Contains(readable, "`prototype-path`:"); got != c.want {
				t.Errorf("prototype in the read list = %v, want %v", got, c.want)
			}
			if strings.Contains(modifiable, "prototype") {
				t.Errorf("the modify list names the prototype:\n%s", modifiable)
			}
			if got := strings.Contains(prompt, "### Screens"); got != c.want {
				t.Errorf("screen rules in the prompt = %v, want %v", got, c.want)
			}
			if !c.want && strings.Contains(prompt, "prototype") {
				t.Error("the prompt mentions prototype")
			}
		})
	}
}

// The path hook lets the ui dispatch read a prototype and refuses to change one.
func TestPrototype_HookAllowsReadAndRefusesWrite(t *testing.T) {
	opts := implementerOpts(t, "ui", true)
	p, err := buildPathPolicy(opts)
	if err != nil {
		t.Fatal(err)
	}
	file := map[string]any{"file_path": filepath.Join(opts.RepoPath, "docs", "prototype", "index.html")}
	if code, msg := runHook(t, p, hookPayload(t, opts.RepoPath, "Read", file)); code != 0 {
		t.Errorf("Read: exit %d (%s), want 0", code, msg)
	}
	for _, tool := range []string{"Write", "Edit"} {
		if code, msg := runHook(t, p, hookPayload(t, opts.RepoPath, tool, file)); code != 2 || !strings.Contains(msg, "outside this step's write: paths") {
			t.Errorf("%s: exit %d (%s), want 2 and a write: refusal", tool, code, msg)
		}
	}
}

func TestPrototype_CriteriaWriterBasesWireframesOnThem(t *testing.T) {
	for _, prototype := range []bool{true, false} {
		opts := renderMatrixOpts(projectconfig.ArchMonolith, "system", "")
		opts.Agent = "acceptance-criteria-writer"
		opts.ScopeRead, opts.ScopeWrite = nil, nil
		opts.RepoPath = repoWithPrototype(t, prototype)
		if got := strings.Contains(mustRender(t, opts), "`Prototype: docs/prototype/orders.html`"); got != prototype {
			t.Errorf("docs/prototype exists = %v: the prompt points at the prototype = %v", prototype, got)
		}
	}
}
