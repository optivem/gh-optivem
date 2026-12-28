package spec

import (
	"strings"
	"testing"
)

func deps(edges ...[2]string) Dependencies {
	d := Dependencies{UseCases: []string{"UC-001", "UC-002", "UC-003", "UC-004"}}
	for _, e := range edges {
		d.Edges = append(d.Edges, DependencyEdge{From: e[0], To: e[1]})
	}
	return d
}

func TestDependencies_Prerequisites(t *testing.T) {
	d := deps([2]string{"UC-004", "UC-002"}, [2]string{"UC-002", "UC-003"})
	if p := d.Prerequisites(); !p["UC-003"]["UC-002"] || !p["UC-003"]["UC-004"] || len(p["UC-003"]) != 2 || len(p["UC-001"]) != 0 {
		t.Errorf("prerequisites = %v", p)
	}
}

func TestDependencies_Cycle(t *testing.T) {
	d := deps([2]string{"UC-004", "UC-001"}, [2]string{"UC-001", "UC-002"}, [2]string{"UC-002", "UC-003"}, [2]string{"UC-003", "UC-001"})
	if c := strings.Join(d.Cycle(), " "); c != "UC-001 UC-002 UC-003 UC-001" {
		t.Errorf("cycle = %s", c)
	}
	if c := strings.Join(deps([2]string{"UC-001", "UC-001"}).Cycle(), " "); c != "UC-001 UC-001" {
		t.Errorf("self cycle = %s", c)
	}
	if c := deps([2]string{"UC-001", "UC-002"}).Cycle(); c != nil {
		t.Errorf("acyclic: cycle = %v", c)
	}
}

func TestCompareUseCaseIDs(t *testing.T) {
	if CompareUseCaseIDs("UC-9", "UC-10") >= 0 || CompareUseCaseIDs("UC-010", "UC-002") <= 0 || CompareUseCaseIDs("UC-001", "UC-001") != 0 {
		t.Error("UC ids must compare by number")
	}
}
