package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestVerifyConfigLangs(t *testing.T) {
	prev := projectConfigPath
	t.Cleanup(func() { projectConfigPath = prev })
	projectConfigPath = ""
	t.Setenv("GH_OPTIVEM_CONFIG", "")

	dir := t.TempDir()
	if got, err := verifyConfigLangs(dir); err != nil || len(got) != 0 {
		t.Errorf("no configs: %v, %v", got, err)
	}
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("gh-optivem-monolith-java.yaml", "system:\n    lang: java\n")
	one := write("gh-optivem-monolith-dotnet.yaml", "system:\n    lang: dotnet\n")
	got, err := verifyConfigLangs(dir)
	if err != nil || !reflect.DeepEqual(got, []string{"dotnet", "java"}) {
		t.Errorf("every config: %v, %v", got, err)
	}
	write("gh-optivem-progress.yaml", "approvals:\n    prototype:\n        by: x\n")
	if got, err := verifyConfigLangs(dir); err != nil || !reflect.DeepEqual(got, []string{"dotnet", "java"}) {
		t.Errorf("with a kickoff progress file: %v, %v", got, err)
	}
	projectConfigPath = one
	if got, _ := verifyConfigLangs(dir); !reflect.DeepEqual(got, []string{"dotnet"}) {
		t.Errorf("-c names one config: %v", got)
	}
}
