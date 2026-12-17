// template_commands.go wires `gh optivem template check`: it checks a
// template repo's template.yaml against the folders under system/ and
// system-test/ and fails on any mismatch.
package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

// templateManifestName is the manifest file a template repo keeps at its root.
const templateManifestName = "template.yaml"

func newTemplateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "template",
		Short: "Template repo checks (template.yaml)",
	}
	cmd.AddCommand(newTemplateCheckCmd())
	return cmd
}

func newTemplateCheckCmd() *cobra.Command {
	var manifest, root string
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Check template.yaml against the system/ and system-test/ folders",
		Long: `Check a template repo's template.yaml against its folders and exit 1 on
any mismatch. Four lists are compared with the folders, as sets:

  • architectures.monolith.languages   the folders under system/monolith/
  • architectures.multitier.backend    system/multitier/backend-<lang>
  • architectures.multitier.frontend   system/multitier/frontend-<lang>
  • test-languages                     the folders under system-test/

Other folders under system/multitier/ (e.g. system/multitier/dotnet) are
ignored: only backend-<lang> and frontend-<lang> define the multitier roles.
A missing or empty list, or no matching folder, is an error too.`,
		Example: `  gh optivem template check
  gh optivem template check --manifest ./template.yaml --root .`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			exitOnError(runTemplateCheck(cmd.OutOrStdout(), manifest, root))
		},
	}
	cmd.Flags().StringVar(&manifest, "manifest", "", "Path to the manifest (default: <root>/template.yaml)")
	cmd.Flags().StringVar(&root, "root", ".", "Repo root holding system/ and system-test/")
	return cmd
}

// templateManifestCheck is one list of the manifest compared with folders.
type templateManifestCheck struct {
	label  string
	path   []string // keys leading to the list in the manifest
	dir    string   // folder under root whose subfolders are compared
	prefix string   // only subfolders with this prefix count; it is cut off
}

var templateManifestChecks = []templateManifestCheck{
	{"monolith languages", []string{"architectures", "monolith", "languages"}, "system/monolith", ""},
	{"multitier backend", []string{"architectures", "multitier", "backend"}, "system/multitier", "backend-"},
	{"multitier frontend", []string{"architectures", "multitier", "frontend"}, "system/multitier", "frontend-"},
	{"test-languages", []string{"test-languages"}, "system-test", ""},
}

// runTemplateCheck checks the manifest against the folders under root,
// prints each problem and a final line, and returns an error when any check
// failed.
func runTemplateCheck(out io.Writer, manifest, root string) error {
	if root == "" {
		root = "."
	}
	if manifest == "" {
		manifest = filepath.Join(root, templateManifestName)
	}
	problems, err := checkTemplateManifest(manifest, root)
	if err != nil {
		return err
	}
	for _, p := range problems {
		fmt.Fprintln(out, p)
	}
	if len(problems) > 0 {
		return fmt.Errorf("template check: %s disagrees with the folders (%d problem(s))", manifest, len(problems))
	}
	fmt.Fprintf(out, "%s matches the folders\n", manifest)
	return nil
}

// checkTemplateManifest returns one line per problem; err is for a manifest
// that cannot be read or parsed at all.
func checkTemplateManifest(manifest, root string) ([]string, error) {
	raw, err := os.ReadFile(manifest)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("template check: manifest not found: %s", manifest)
		}
		return nil, fmt.Errorf("template check: read %s: %w", manifest, err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("template check: parse %s: %w", manifest, err)
	}
	var problems []string
	for _, c := range templateManifestChecks {
		want, problem := manifestList(doc, c.path)
		if problem != "" {
			problems = append(problems, fmt.Sprintf("ERROR %s: %s", c.label, problem))
			continue
		}
		got, err := templateFolders(filepath.Join(root, filepath.FromSlash(c.dir)), c.prefix)
		if err != nil {
			return nil, err
		}
		if len(got) == 0 {
			problems = append(problems, fmt.Sprintf("ERROR %s: no matching folders under %s", c.label, c.dir))
			continue
		}
		if !slices.Equal(want, got) {
			problems = append(problems, fmt.Sprintf("MISMATCH %s: manifest=[%s] folders=[%s]",
				c.label, strings.Join(want, " "), strings.Join(got, " ")))
		}
	}
	return problems, nil
}

// manifestList returns the sorted, de-duplicated list of strings at path, or
// a problem when it is missing, not a list or empty.
func manifestList(doc map[string]any, path []string) ([]string, string) {
	name := strings.Join(path, ".")
	var node any = doc
	for _, key := range path {
		m, ok := node.(map[string]any)
		if !ok {
			return nil, fmt.Sprintf("manifest has no %s list", name)
		}
		if node, ok = m[key]; !ok {
			return nil, fmt.Sprintf("manifest has no %s list", name)
		}
	}
	items, ok := node.([]any)
	if !ok {
		return nil, fmt.Sprintf("manifest %s is not a list", name)
	}
	var out []string
	for _, it := range items {
		s := strings.TrimSpace(fmt.Sprint(it))
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Sprintf("manifest %s list is empty", name)
	}
	slices.Sort(out)
	return out, ""
}

// templateFolders returns the sorted names of dir's subfolders that start
// with prefix, with the prefix cut off. A missing dir has no folders.
func templateFolders(dir, prefix string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("template check: read %s: %w", dir, err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name, ok := strings.CutPrefix(e.Name(), prefix)
		if ok && name != "" {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out, nil
}
