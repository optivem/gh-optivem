package runner

import (
	"strings"
	"testing"
)

func twoSystems() *SystemConfig {
	return &SystemConfig{Systems: []SystemEntry{
		{Label: "real", ComposeFile: "docker-compose.real.yml"},
		{Label: "stub", ComposeFile: "docker-compose.stub.yml"},
	}}
}

func labelsOf(c *SystemConfig) []string {
	var out []string
	for _, s := range c.Systems {
		out = append(out, s.Label)
	}
	return out
}

func TestLimit_StubOnly(t *testing.T) {
	got, err := twoSystems().Limit([]string{"stub"})
	if err != nil {
		t.Fatal(err)
	}
	if l := labelsOf(got); len(l) != 1 || l[0] != "stub" {
		t.Fatalf("labels = %v, want [stub]", l)
	}
}

func TestLimit_DefaultKeepsEverySystem(t *testing.T) {
	sys := twoSystems()
	got, err := sys.Limit(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != sys {
		t.Fatalf("no labels must return the config unchanged, got %v", labelsOf(got))
	}
}

func TestLimit_UnknownLabelNamesAvailable(t *testing.T) {
	_, err := twoSystems().Limit([]string{"stubb"})
	if err == nil || !strings.Contains(err.Error(), "stubb") || !strings.Contains(err.Error(), "Available: real, stub") {
		t.Fatalf("err = %v, want unknown-label error naming available labels", err)
	}
}

func testsWithSystems() *TestsConfig {
	return &TestsConfig{Suites: []Suite{
		{ID: "acceptance-parallel-api", System: "stub"},
		{ID: "acceptance-isolated-api", System: "stub"},
		{ID: "contract-real", System: "real"},
		{ID: "e2e-api"},
	}}
}

func TestSystemsForSuites(t *testing.T) {
	tests := testsWithSystems()
	cases := []struct {
		name    string
		ids     []string
		want    []string
		wantOK  bool
		wantErr bool
	}{
		{name: "acceptance needs only stub", ids: []string{"acceptance-parallel-api", "acceptance-isolated-api"}, want: []string{"stub"}, wantOK: true},
		{name: "mixed needs both", ids: []string{"contract-real", "acceptance-parallel-api"}, want: []string{"stub", "real"}, wantOK: true},
		{name: "unlabelled suite needs every system", ids: []string{"e2e-api"}},
		{name: "unknown id is an error", ids: []string{"nope"}, wantErr: true},
		{name: "no ids needs every system"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok, err := tests.SystemsForSuites(tc.ids)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if ok != tc.wantOK || strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("got %v ok=%v, want %v ok=%v", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestProbedSystems(t *testing.T) {
	sys := twoSystems()
	stubOnly, err := probedSystems(sys, []Suite{{ID: "a", System: "stub"}})
	if err != nil {
		t.Fatal(err)
	}
	if l := labelsOf(stubOnly); len(l) != 1 || l[0] != "stub" {
		t.Fatalf("labelled suites: probed %v, want [stub]", l)
	}
	if got, err := probedSystems(sys, []Suite{{ID: "a", System: "stub"}, {ID: "b"}}); err != nil || got != sys {
		t.Fatalf("an unlabelled suite must probe every system, got %v err %v", labelsOf(got), err)
	}
	if _, err := probedSystems(sys, []Suite{{ID: "a", System: "stbu"}}); err == nil {
		t.Fatal("a system: label matching no system must be an error, not probe every system")
	}
}
