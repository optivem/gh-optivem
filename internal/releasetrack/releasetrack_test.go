package releasetrack

import (
	"strings"
	"testing"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		path string
		want Category
	}{
		{"VERSION", Neutral},

		{"internal/atdd/process/process-flow.yaml", ATDD},
		{"internal/atdd/assets/runtime/agents/atdd/writer.md", ATDD},
		{"internal/claude/assets/embed.go", ATDD},
		{"implement_commands.go", ATDD},
		{"characterize_commands_test.go", ATDD},
		{"testdata/shop/gh-optivem-monolith-java.yaml", ATDD},
		{"docs/how-it-works.md", ATDD},
		{"plans/product/x.md", ATDD},
		{"reports/run.md", ATDD},
		{".claude/agents/x.md", ATDD},
		{"README.md", ATDD},
		{"BACKLOG.md", ATDD},
		{`internal\atdd\phase_scopes.go`, ATDD},
		{"./docs/tbd.md", ATDD},

		{"internal/scaffolding/templates/x.tmpl", Scaffolding},
		{"internal/scaffolding/steps/project.go", Scaffolding},

		{"internal/config/config.go", Shared},
		{"internal/kernel/version/version.go", Shared},
		{"internal/spec/config.go", Shared},
		{"internal/engine/statemachine/load.go", Shared},
		{"internal/build/runner/x.go", Shared},
		{".github/workflows/gh-acceptance-stage.yml", Shared},
		{"go.mod", Shared},
		{"go.sum", Shared},
		{"main.go", Shared},
		{".goreleaser.yml", Shared},

		// Fail safe: no rule names these.
		{"internal/atddx/foo.go", Unlisted},
		{"internal/kickoff/agent.go", Unlisted},
		{"internal/releasetrack/releasetrack.go", Unlisted},
		{"config_commands.go", Unlisted},
		{"docs", Unlisted},
		{"internal/scaffolding", Unlisted},
		{"sub/README.md", Unlisted},
		{"LICENSE", Unlisted},
		{"VERSION.bak", Unlisted},
	}
	for _, c := range cases {
		if got := Classify(c.path); got != c.want {
			t.Errorf("Classify(%q) = %s, want %s", c.path, got, c.want)
		}
	}
}

func TestDecide(t *testing.T) {
	cases := []struct {
		name     string
		paths    []string
		want     Track
		wantCore bool
	}{
		{"atdd only", []string{"internal/atdd/a.go", "docs/x.md", "VERSION"}, Fast, false},
		{"atdd plus scaffolding", []string{"internal/atdd/a.go", "internal/scaffolding/b.go"}, Full, true},
		{"atdd plus shared", []string{"internal/claude/a.md", "go.sum"}, Full, true},
		{"atdd plus unlisted", []string{"internal/atdd/a.go", "newdir/x.go"}, Full, true},
		{"workflow change", []string{".github/workflows/x.yml"}, Full, true},
		{"only VERSION bump", []string{"VERSION"}, None, false},
		{"empty diff", nil, None, false},
		{"blank lines ignored", []string{"", "  ", "plans/a.md"}, Fast, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := Decide(c.paths)
			if d.Track != c.want || d.CoreChanged != c.wantCore {
				t.Errorf("Decide(%q) = track %s core %t, want track %s core %t", c.paths, d.Track, d.CoreChanged, c.want, c.wantCore)
			}
		})
	}
}

func TestReportListsEveryCategory(t *testing.T) {
	r := Decide([]string{"internal/atdd/a.go", "internal/scaffolding/b.go", "x/y"}).Report()
	for _, want := range []string{"`full`", "scaffolding (1)", "unlisted (1)", "atdd (1)", "`x/y`"} {
		if !strings.Contains(r, want) {
			t.Errorf("report missing %q:\n%s", want, r)
		}
	}
}
