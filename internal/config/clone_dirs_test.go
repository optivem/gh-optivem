package config

import (
	"path/filepath"
	"testing"
)

func TestResolveCloneDirs_TemplateFolderIsNamedAfterTheTemplate(t *testing.T) {
	if got, want := resolveCloneDirs("work", "monorepo", "monolith").Template, filepath.Join("work", "template"); got != want {
		t.Errorf("Template = %q, want %q", got, want)
	}
}
