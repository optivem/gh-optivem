package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// ComposeProjectName returns the compose project name of a stack: the `name`
// docker compose resolves (`docker compose config`), falling back, when docker
// cannot be queried, to Compose's own default — COMPOSE_PROJECT_NAME, the
// compose file's top-level `name:`, else the compose file's directory name,
// normalised (lowercase, [a-z0-9_-]).
func ComposeProjectName(s SystemEntry, cwd string) string {
	if out, err := composeConfigJSON(s.ComposeFile, cwd); err == nil {
		var doc struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(out, &doc) == nil && doc.Name != "" {
			return doc.Name
		}
	}
	return defaultComposeProjectName(s.ComposeFile, cwd)
}

var composeNameUnsafe = regexp.MustCompile(`[^a-z0-9_-]+`)

func normalizeComposeProjectName(name string) string {
	return strings.TrimLeft(composeNameUnsafe.ReplaceAllString(strings.ToLower(name), ""), "_-")
}

func defaultComposeProjectName(composeFile, cwd string) string {
	if env := os.Getenv("COMPOSE_PROJECT_NAME"); env != "" {
		return normalizeComposeProjectName(env)
	}
	path := composeFile
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	if data, err := os.ReadFile(path); err == nil {
		var doc struct {
			Name string `yaml:"name"`
		}
		if yaml.Unmarshal(data, &doc) == nil && doc.Name != "" {
			return normalizeComposeProjectName(doc.Name)
		}
	}
	abs, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		abs = filepath.Dir(path)
	}
	return normalizeComposeProjectName(filepath.Base(abs))
}
