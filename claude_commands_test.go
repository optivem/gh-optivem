package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestClaudeSubcommands_PrintDeprecationAndWriteNothing(t *testing.T) {
	for _, name := range []string{"install", "configure", "setup", "check"} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)

			cmd := newClaudeCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{name})
			if err := cmd.Execute(); err != nil {
				t.Fatalf("claude %s: want exit 0, got %v", name, err)
			}

			got := out.String()
			for _, want := range []string{
				"gh optivem claude " + name + " is deprecated",
				claudeMarketplaceAddCmd,
				claudePluginInstallCmd,
				"/optivem:setup",
				`"Bash(*)"`,
				`"PowerShell(*)"`,
				"~/.claude/settings.json",
			} {
				if !strings.Contains(got, want) {
					t.Errorf("output missing %q:\n%s", want, got)
				}
			}

			entries, err := os.ReadDir(home)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Errorf("claude %s wrote into the home directory: %v", name, entries)
			}
		})
	}
}
