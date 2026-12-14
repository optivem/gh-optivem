package main

import (
	"testing"

	"github.com/optivem/gh-optivem/internal/devworkflow/codereview"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func TestCodeReviewThresholds_DefaultsAndConfig(t *testing.T) {
	want := codereview.Thresholds{Stories: 5, Lines: 500, Days: 14}
	if got := codeReviewThresholds(nil); got != want {
		t.Errorf("no gh-optivem.yaml: %+v, want %+v", got, want)
	}
	if got := codeReviewThresholds(&projectconfig.Config{}); got != want {
		t.Errorf("no code-review: block: %+v, want %+v", got, want)
	}
	cfg := &projectconfig.Config{CodeReview: projectconfig.CodeReview{Stories: 2, Days: 7}}
	if got := codeReviewThresholds(cfg); got != (codereview.Thresholds{Stories: 2, Lines: 500, Days: 7}) {
		t.Errorf("configured: %+v", got)
	}
}

func TestCodeReviewCmd_HasCheck(t *testing.T) {
	cmd := newCodeReviewCmd()
	sub, _, err := cmd.Find([]string{"check"})
	if err != nil || sub.Name() != "check" {
		t.Fatalf("code-review check not found: %v", err)
	}
	if sub.Args(sub, []string{"x"}) == nil {
		t.Error("check accepts arguments, want none")
	}
}
