package main

import (
	"testing"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// A system tier in a language with no compile recipe is skipped, not failed:
// system.lang is informational, so ATDD on e.g. a PHP project must not error
// when an agent runs `gh optivem system compile`.
func TestCompileSystem_UnrecognizedLangSkips(t *testing.T) {
	for _, lang := range []string{"php", ""} {
		cfg := &projectconfig.Config{System: projectconfig.System{
			Architecture: projectconfig.ArchMonolith,
			Path:         "does-not-exist",
			Repo:         "owner/repo",
			Lang:         lang,
		}}
		sum := &compileSummary{}
		if err := compileSystem(cfg, sum); err != nil {
			t.Errorf("lang %q: compileSystem error = %v, want nil (skip)", lang, err)
		}
		if len(sum.rows) != 0 {
			t.Errorf("lang %q: recorded %d compile rows, want 0", lang, len(sum.rows))
		}
	}
}
