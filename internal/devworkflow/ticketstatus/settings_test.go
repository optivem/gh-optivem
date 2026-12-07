package ticketstatus

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSettings(t *testing.T, content string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".claude", "optivem.json"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestLoadStatuses(t *testing.T) {
	root := writeSettings(t, `{"statusSource":"labels","statuses":{"ready":"Todo","inAcceptance":"In Acceptance","inQa":"In QA","done":"Shipped","inReview":null}}`)
	got, err := LoadStatuses(root)
	if err != nil {
		t.Fatal(err)
	}
	want := Statuses{Ready: "Todo", InAcceptance: "In Acceptance", InQa: "In QA", Done: "Shipped", StatusSource: SourceLabels}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestLoadStatusesDefaults(t *testing.T) {
	root := writeSettings(t, `{"statuses":{"inAcceptance":"In Acceptance"}}`)
	got, err := LoadStatuses(root)
	if err != nil {
		t.Fatal(err)
	}
	want := Statuses{Ready: "Ready", InAcceptance: "In Acceptance", Done: "Done", StatusSource: SourceAuto}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestLoadStatusesErrors(t *testing.T) {
	tests := []struct{ name, content, wantErr string }{
		{"malformed", `{not json`, "parse"},
		{"missing inAcceptance", `{"statuses":{"done":"Done"}}`, "inAcceptance"},
		{"null inAcceptance", `{"statuses":{"inAcceptance":null}}`, "inAcceptance"},
		{"whitespace inAcceptance", `{"statuses":{"inAcceptance":"   "}}`, "whitespace"},
		{"whitespace inQa", `{"statuses":{"inAcceptance":"X","inQa":" "}}`, "whitespace"},
		{"bad source", `{"statusSource":"jira","statuses":{"inAcceptance":"X"}}`, "statusSource"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadStatuses(writeSettings(t, tc.content))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestLoadStatusesMissingFile(t *testing.T) {
	if _, err := LoadStatuses(t.TempDir()); err == nil {
		t.Fatal("expected error for missing file")
	}
}
