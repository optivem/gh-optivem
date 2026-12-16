package steps

import (
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/config"
)

func TestWriteBadges_Unfiltered(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	writeBadges(&b, [][2]string{
		{"u/a.yml", "a"},
		{"u/b.yml", "b"},
	})
	want := "[![a](u/a.yml/badge.svg)](u/a.yml)\n[![b](u/b.yml/badge.svg)](u/b.yml)\n"
	if b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}

func TestPipelineBadges_RecurringStagesOnly(t *testing.T) {
	t.Parallel()
	got := pipelineBadges("base", &config.Config{IncludeLegacy: true})
	if len(got) != 2 {
		t.Fatalf("got %d badges, want 2: %v", len(got), got)
	}
}
