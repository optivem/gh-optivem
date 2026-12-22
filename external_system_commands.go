// external_system_commands.go wires `gh optivem external-system add`: the
// registry and Docker Compose edits of docs/onboard-external-system.md (steps
// 2 and 4), applied to every config and compose file of the repo at once.
//
// Every edit is planned in memory first and only then written, so a file that
// can't be edited stops the command with nothing changed. The edits insert
// lines into the text rather than re-render the YAML, so comments, line
// endings and layout stay as they are; each result is parsed again and
// compared with the intended document before it is accepted.
package main

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/optivem/gh-optivem/internal/atdd/process/configcheck"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/repolocator"
	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// The systems.yaml labels whose compose files are edited.
const (
	stubSystemLabel = "stub"
	realSystemLabel = "real"
)

func newExternalSystemCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "external-system",
		Short: "Onboard the external systems the project uses",
	}
	cmd.AddCommand(newExternalSystemAddCmd())
	return cmd
}

func newExternalSystemAddCmd() *cobra.Command {
	var realURL string
	var noAPIKey bool
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Register an external system and wire its stub in every config and compose file",
		Long: `Apply steps 2 and 4 of docs/onboard-external-system.md for a new external
system, in the current directory (the repo root):

  - gh-optivem.yaml and every gh-optivem-*.yaml: an external-systems: entry with
    real-kind: test-instance and the stub the existing systems use (kind:
    component configs hold no external systems and are left out);
  - the stub folder: mappings/<name>-health.json;
  - every stub and real compose file next to each systems.yaml:
    <NAME>_API_URL and <NAME>_API_KEY for the services that already call an
    external system;
  - every systems.yaml: the stub's health probe.

It copies the shape of the external systems already there, so the repo needs at
least one. Comments and layout are kept and each config is validated before
anything is written. When a file can't be edited, the command names it and
changes nothing. Running it again adds nothing twice.

A provider with no sandbox (real-kind: simulator) needs a simulator you build,
so onboard that one by hand with the guide.`,
		Example: `  gh optivem external-system add email --real-url https://sandbox.email-provider.example/v1
  gh optivem external-system add crm --real-url https://jsonplaceholder.typicode.com --no-api-key`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			if projectConfigPath != "" {
				exitOnError(fmt.Errorf("external-system add edits every config of the repo; drop --config/-c"))
			}
			exitOnError(runExternalSystemAdd(os.Stdout, ".", externalSystemAdd{name: args[0], realURL: realURL, apiKey: !noAPIKey}))
		},
	}
	cmd.Flags().StringVar(&realURL, "real-url", "", "URL of the provider's sandbox, set as <NAME>_API_URL in the real compose files (required)")
	cmd.Flags().BoolVar(&noAPIKey, "no-api-key", false, "The provider needs no API key: leave out <NAME>_API_KEY")
	if err := cmd.MarkFlagRequired("real-url"); err != nil {
		panic(err)
	}
	return cmd
}

// externalSystemAdd is the system to onboard.
type externalSystemAdd struct {
	name    string
	realURL string
	apiKey  bool
}

// externalSystemName is stricter than YAML needs: the name is also a driver
// folder (a Java package), a URL prefix and an environment variable prefix.
var externalSystemName = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

func (a externalSystemAdd) validate() error {
	if !externalSystemName.MatchString(a.name) {
		return fmt.Errorf("external system name %q must be lowercase letters and digits, starting with a letter: it is also the driver folder, the stub's URL prefix and the environment variable prefix", a.name)
	}
	u, err := url.Parse(a.realURL)
	if err != nil {
		return fmt.Errorf("--real-url: %w", err)
	}
	if u.User != nil {
		return fmt.Errorf("--real-url must not hold a user name or password: it is written into committed files")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || strings.ContainsAny(a.realURL, " \t\r\n\"'$#") {
		return fmt.Errorf("--real-url %q must be a plain http(s) URL", a.realURL)
	}
	return nil
}

func apiURLVar(system string) string {
	return strings.ToUpper(strings.ReplaceAll(system, "-", "_")) + "_API_URL"
}

func (a externalSystemAdd) apiKeyVar() string { return strings.ToUpper(a.name) + "_API_KEY" }

// plannedFile is one file the command looked at. before is nil for a new file.
type plannedFile struct {
	path          string
	before, after []byte
}

func (f plannedFile) changed() bool { return string(f.before) != string(f.after) }

// runExternalSystemAdd plans every edit in dir and, when all of them can be
// made, writes them.
func runExternalSystemAdd(out io.Writer, dir string, add externalSystemAdd) error {
	if err := add.validate(); err != nil {
		return err
	}
	files, err := planExternalSystemAdd(out, dir, add)
	if err != nil {
		return fmt.Errorf("external-system add %s: nothing was changed:\n%w", add.name, err)
	}
	var changed []plannedFile
	for _, f := range files {
		if f.changed() {
			changed = append(changed, f)
		}
	}
	if err := writePlannedFiles(changed); err != nil {
		return fmt.Errorf("external-system add %s: %w", add.name, err)
	}
	for _, f := range changed {
		fmt.Fprintf(out, "updated %s\n", filepath.ToSlash(f.path))
	}
	fmt.Fprintf(out, "External system %s: %d file(s) updated, %d already up to date.\n", add.name, len(changed), len(files)-len(changed))
	if add.apiKey {
		fmt.Fprintf(out, "The real stacks now start only with %s set, locally and in the workflows that run them.\n", add.apiKeyVar())
	}
	fmt.Fprintf(out, "Next: the driver, the system code that reads %s and the test configuration (docs/onboard-external-system.md, steps 3, 4 and 5).\n", apiURLVar(add.name))
	return nil
}

// planExternalSystemAdd returns every file the command covers with its new
// content. The error lists every file that can't be edited, not just the
// first.
func planExternalSystemAdd(out io.Writer, dir string, add externalSystemAdd) ([]plannedFile, error) {
	configs, err := preCommitConfigs(dir, "")
	if err != nil {
		return nil, fmt.Errorf("no %s or %s in %s", projectconfig.Path, allConfigsGlob, dir)
	}
	var files []plannedFile
	var errs []error
	stacks := map[string]bool{}
	// Every registered external system, from all configs: several can share a
	// compose file (a latest/legacy pair, two systems files in one folder).
	registered := map[string]bool{}
	mappings := map[string]bool{}
	systemConfigs := 0
	for _, path := range configs {
		cfg, err := configcheck.LoadFromPathAnySchemaVersion(path)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if cfg.IsComponent() {
			fmt.Fprintf(out, "skipped %s: kind: %s holds no external systems\n", filepath.ToSlash(path), projectconfig.KindComponent)
			continue
		}
		systemConfigs++
		f, stub, err := planConfig(path, cfg, add)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", path, err))
			continue
		}
		files = append(files, f)
		mapping, err := healthMappingPath(dir, cfg, stub, add)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", path, err))
		} else {
			mappings[mapping] = true
		}
		if cfg.System.Config == "" {
			errs = append(errs, fmt.Errorf("%s: system.config is not set, so its compose files can't be found", path))
			continue
		}
		stacks[resolveUnderBase(dir, cfg.System.Config)] = true
		for _, name := range cfg.ExternalSystemNames() {
			registered[name] = true
		}
	}
	if systemConfigs == 0 && len(errs) == 0 {
		return nil, fmt.Errorf("no kind: %s config in %s", projectconfig.KindSystem, dir)
	}
	for _, path := range sortedSet(mappings) {
		f, err := planHealthMapping(path, add)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", path, err))
			continue
		}
		files = append(files, f)
	}
	delete(registered, add.name)
	others := sortedSet(registered)
	seen := map[string]bool{}
	for _, path := range sortedSet(stacks) {
		stackFiles, err := planStack(path, others, seen, add)
		files = append(files, stackFiles...)
		if err != nil {
			errs = append(errs, err)
		}
	}
	return files, errors.Join(errs...)
}

func sortedSet(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// planConfig adds the external-systems: entry to one config and returns the
// stub the new system uses: the one every registered system shares.
func planConfig(path string, cfg *projectconfig.Config, add externalSystemAdd) (plannedFile, projectconfig.ExternalSpec, error) {
	var stub projectconfig.ExternalSpec
	data, err := os.ReadFile(path)
	if err != nil {
		return plannedFile{}, stub, err
	}
	same := plannedFile{path: path, before: data, after: data}
	if es, ok := cfg.ExternalSystems[add.name]; ok {
		if es.RealKind != projectconfig.RealKindTestInstance {
			return plannedFile{}, stub, fmt.Errorf("%s is already registered with real-kind: %s, this command adds only %s systems", add.name, es.RealKind, projectconfig.RealKindTestInstance)
		}
		return same, es.Stub, nil
	}
	if !cfg.HasExternalSystems() {
		return plannedFile{}, stub, fmt.Errorf("no external-systems: to copy the stub from; register the first one by hand")
	}
	for _, name := range cfg.ExternalSystemNames() {
		if strings.EqualFold(name, add.name) {
			return plannedFile{}, stub, fmt.Errorf("external-systems: holds %s, which differs from %s only in case; rename it", name, add.name)
		}
		es := cfg.ExternalSystems[name].Stub
		if !stub.IsEmpty() && es != stub {
			return plannedFile{}, stub, fmt.Errorf("the external systems have different stubs (%s and %s), so which one %s uses is unclear; register it by hand", stub.Path, es.Path, add.name)
		}
		stub = es
	}
	root, err := parseYAMLMapping(data)
	if err != nil {
		return plannedFile{}, stub, err
	}
	systems := mappingValue(root.Content[0], "external-systems")
	if systems == nil || systems.Kind != yaml.MappingNode || len(systems.Content) < 2 {
		return plannedFile{}, stub, fmt.Errorf("external-systems: is not a mapping")
	}
	key, value := systems.Content[len(systems.Content)-2], systems.Content[len(systems.Content)-1]
	if value.Kind != yaml.MappingNode || value.Style&yaml.FlowStyle != 0 || len(value.Content) == 0 {
		return plannedFile{}, stub, fmt.Errorf("external-systems.%s is not a block mapping (one key per line)", key.Value)
	}
	pad := strings.Repeat(" ", key.Column-1)
	step := strings.Repeat(" ", max(value.Content[0].Column-key.Column, 1))
	repo, err := yamlScalar(stub.Repo)
	if err != nil {
		return plannedFile{}, stub, err
	}
	stubPath, err := yamlScalar(stub.Path)
	if err != nil {
		return plannedFile{}, stub, err
	}
	after, err := insertYAML(data, root, []yamlInsertion{{parent: systems, index: len(systems.Content), lines: []string{
		pad + add.name + ":",
		pad + step + "real-kind: " + string(projectconfig.RealKindTestInstance),
		pad + step + "stub:",
		pad + step + step + "path: " + stubPath,
		pad + step + step + "repo: " + repo,
	}}})
	if err != nil {
		return plannedFile{}, stub, err
	}
	if _, err := projectconfig.Parse(after, path); err != nil {
		return plannedFile{}, stub, fmt.Errorf("the config is not valid with %s added: %w", add.name, err)
	}
	return plannedFile{path: path, before: data, after: after}, stub, nil
}

func yamlScalar(s string) (string, error) {
	b, err := yaml.Marshal(s)
	return strings.TrimSpace(string(b)), err
}

// healthMappingPath locates the system's WireMock health mapping: under the
// repo root in a mono-repo, in the stub repo's sibling clone otherwise.
func healthMappingPath(dir string, cfg *projectconfig.Config, stub projectconfig.ExternalSpec, add externalSystemAdd) (string, error) {
	base := dir
	if cfg.RepoStrategy != projectconfig.RepoStrategyMonoRepo {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return "", err
		}
		repos, err := repolocator.Resolve(cfg, "", abs)
		if err != nil {
			return "", err
		}
		local, ok := repos.Local[stub.Repo]
		if !ok {
			return "", fmt.Errorf("no local clone found for the stub repo %s", stub.Repo)
		}
		base = local
	}
	return filepath.Join(base, filepath.FromSlash(stub.Path), "mappings", add.name+"-health.json"), nil
}

// planHealthMapping creates the health mapping, or checks the one there
// answers the probe's URL.
func planHealthMapping(path string, add externalSystemAdd) (plannedFile, error) {
	healthURL := "/" + add.name + "/health"
	data, err := os.ReadFile(path)
	if err == nil {
		if !strings.Contains(string(data), `"`+healthURL+`"`) {
			return plannedFile{}, fmt.Errorf("exists but doesn't map %s", healthURL)
		}
		return plannedFile{path: path, before: data, after: data}, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return plannedFile{}, err
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || !info.IsDir() {
		return plannedFile{}, fmt.Errorf("the stub's mappings folder is missing")
	}
	return plannedFile{path: path, after: []byte(`{
  "request": {
    "method": "GET",
    "url": "` + healthURL + `"
  },
  "response": {
    "status": 200
  }
}
`)}, nil
}

// planStack edits one systems.yaml and the compose files next to it. others
// are the external systems already registered; seen holds the files planned so
// far, so one that two configs or systems files reach is planned once.
func planStack(path string, others []string, seen map[string]bool, add externalSystemAdd) ([]plannedFile, error) {
	if first, err := firstVisit(seen, path); err != nil || !first {
		return nil, err
	}
	sys, err := runner.LoadSystem(path)
	if err != nil {
		return nil, err
	}
	var files []plannedFile
	var errs []error
	labels := map[string]bool{}
	for _, entry := range sys.Systems {
		if entry.Label != stubSystemLabel && entry.Label != realSystemLabel {
			errs = append(errs, fmt.Errorf("%s: systems label %q is neither %s nor %s, so what its compose file needs is unknown", path, entry.Label, stubSystemLabel, realSystemLabel))
			continue
		}
		labels[entry.Label] = true
		// systems.yaml names the local compose file; the pipeline one sits
		// next to it.
		composeFiles, err := filepath.Glob(filepath.Join(filepath.Dir(path), "docker-compose.*."+entry.Label+".yml"))
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", path, err))
			continue
		}
		if named := resolveUnderBase(filepath.Dir(path), entry.ComposeFile); !slices.Contains(composeFiles, named) {
			composeFiles = append(composeFiles, named)
		}
		for _, compose := range composeFiles {
			first, err := firstVisit(seen, compose)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if !first {
				continue
			}
			f, err := planCompose(compose, entry.Label == stubSystemLabel, others, add)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", compose, err))
				continue
			}
			files = append(files, f)
		}
	}
	for _, label := range []string{stubSystemLabel, realSystemLabel} {
		if !labels[label] {
			errs = append(errs, fmt.Errorf("%s: no system labelled %s", path, label))
		}
	}
	if labels[stubSystemLabel] {
		f, err := planHealthProbe(path, others, add)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", path, err))
		} else {
			files = append(files, f)
		}
	}
	return files, errors.Join(errs...)
}

// firstVisit records path in seen, whatever way it is spelled, and reports
// whether it was new.
func firstVisit(seen map[string]bool, path string) (bool, error) {
	abs, err := filepath.Abs(path)
	if err != nil || seen[abs] {
		return false, err
	}
	seen[abs] = true
	return true, nil
}

// planHealthProbe adds the stub's health probe to the stub system of a
// systems.yaml, next to the probe of a registered system.
func planHealthProbe(path string, others []string, add externalSystemAdd) (plannedFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return plannedFile{}, err
	}
	root, err := parseYAMLMapping(data)
	if err != nil {
		return plannedFile{}, err
	}
	var insertions []yamlInsertion
	for _, system := range mappingValue(root.Content[0], "systems").Content {
		if scalarValue(mappingValue(system, "label")) != stubSystemLabel {
			continue
		}
		probes := mappingValue(system, "externalSystems")
		if probes == nil || probes.Kind != yaml.SequenceNode || len(probes.Content) == 0 {
			return plannedFile{}, fmt.Errorf("the %s system has no externalSystems: probe to copy", stubSystemLabel)
		}
		base, container, there := "", "", false
		for _, probe := range probes.Content {
			probeURL := scalarValue(mappingValue(probe, "url"))
			if strings.HasSuffix(probeURL, "/"+add.name+"/health") {
				there = true
			}
			for _, other := range others {
				if b, ok := strings.CutSuffix(probeURL, "/"+other+"/health"); ok {
					base, container = b, scalarValue(mappingValue(probe, "containerName"))
				}
			}
		}
		if there {
			continue
		}
		if base == "" || container == "" {
			return plannedFile{}, fmt.Errorf("the %s system has no probe of a registered external system (url .../<name>/health and a containerName) to copy", stubSystemLabel)
		}
		pad, err := yamlLineIndent(data, probes.Content[len(probes.Content)-1].Line)
		if err != nil {
			return plannedFile{}, err
		}
		insertions = append(insertions, yamlInsertion{parent: probes, index: len(probes.Content), lines: []string{
			pad + "- name: " + strings.ToUpper(add.name[:1]) + add.name[1:] + " API (Stub)",
			pad + "  url: " + base + "/" + add.name + "/health",
			pad + "  containerName: " + container,
		}})
	}
	after, err := insertYAML(data, root, insertions)
	return plannedFile{path: path, before: data, after: after}, err
}

// planCompose adds the system's URL and key to every service of a compose
// file that already gets a registered external system's URL.
func planCompose(path string, stub bool, others []string, add externalSystemAdd) (plannedFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return plannedFile{}, err
	}
	root, err := parseYAMLMapping(data)
	if err != nil {
		return plannedFile{}, err
	}
	services := mappingValue(root.Content[0], "services")
	if services == nil || services.Kind != yaml.MappingNode {
		return plannedFile{}, fmt.Errorf("no services:")
	}
	var insertions []yamlInsertion
	found := false
	isRegisteredURL := func(v envVar) bool {
		return slices.ContainsFunc(others, func(o string) bool { return v.name == apiURLVar(o) })
	}
	for i := 1; i < len(services.Content); i += 2 {
		env := mappingValue(services.Content[i], "environment")
		vars := environmentVars(env)
		at := slices.IndexFunc(vars, isRegisteredURL)
		if at < 0 {
			effective, err := resolvedEnvironment(services.Content[i])
			if err != nil {
				return plannedFile{}, fmt.Errorf("service %s: %w", services.Content[i-1].Value, err)
			}
			if j := slices.IndexFunc(effective, isRegisteredURL); j >= 0 {
				return plannedFile{}, fmt.Errorf("service %s gets %s through a YAML alias or merge key, which can't be extended; add %s by hand", services.Content[i-1].Value, effective[j].name, apiURLVar(add.name))
			}
			continue
		}
		found = true
		wantURL := add.realURL
		if stub {
			if wantURL, err = stubURL(vars[at], others, add); err != nil {
				return plannedFile{}, err
			}
		}
		insertion, err := planEnvironment(data, env, vars, wantURL, stub, add)
		if err != nil {
			return plannedFile{}, fmt.Errorf("service %s: %w", services.Content[i-1].Value, err)
		}
		if len(insertion.lines) > 0 {
			insertions = append(insertions, insertion)
		}
	}
	if !found {
		return plannedFile{}, fmt.Errorf("no service gets the <NAME>_API_URL of a registered external system (%s), so where %s belongs is unknown", strings.Join(slices.Compact(slices.Sorted(slices.Values(others))), ", "), apiURLVar(add.name))
	}
	after, err := insertYAML(data, root, insertions)
	return plannedFile{path: path, before: data, after: after}, err
}

// stubURL derives the new system's stub URL from a registered system's:
// http://external-system-stubs:8080/erp -> http://external-system-stubs:8080/email.
func stubURL(from envVar, others []string, add externalSystemAdd) (string, error) {
	for _, other := range others {
		if base, ok := strings.CutSuffix(from.value, "/"+other); ok && from.name == apiURLVar(other) {
			return base + "/" + add.name, nil
		}
	}
	return "", fmt.Errorf("%s=%s doesn't end in the system's name, so the stub URL of %s can't be derived from it", from.name, from.value, add.name)
}

// envVar is one entry of a compose environment: block. index is the position
// just after it in the block's Content.
type envVar struct {
	name, value string
	index       int
}

// environmentVars reads both compose forms: a list of NAME=value and a
// mapping.
func environmentVars(env *yaml.Node) []envVar {
	var vars []envVar
	switch {
	case env == nil:
	case env.Kind == yaml.SequenceNode:
		for i, item := range env.Content {
			name, value, _ := strings.Cut(item.Value, "=")
			vars = append(vars, envVar{name: name, value: value, index: i + 1})
		}
	case env.Kind == yaml.MappingNode:
		for i := 0; i+1 < len(env.Content); i += 2 {
			vars = append(vars, envVar{name: env.Content[i].Value, value: env.Content[i+1].Value, index: i + 2})
		}
	}
	return vars
}

// resolvedEnvironment is what a service's environment holds once its YAML
// aliases and merge keys (<<) are followed.
func resolvedEnvironment(service *yaml.Node) ([]envVar, error) {
	var s struct {
		Environment any `yaml:"environment"`
	}
	if err := service.Decode(&s); err != nil {
		return nil, err
	}
	var env yaml.Node
	if err := env.Encode(s.Environment); err != nil {
		return nil, err
	}
	return environmentVars(&env), nil
}

// planEnvironment adds the missing variables after the last external system's.
// A URL that is already there with another value is an error: the command
// neither overwrites it nor pretends it applied its own.
func planEnvironment(data []byte, env *yaml.Node, vars []envVar, wantURL string, stub bool, add externalSystemAdd) (yamlInsertion, error) {
	urlVar, keyVar := apiURLVar(add.name), add.apiKeyVar()
	hasURL, hasKey := false, false
	last, own := 0, 0
	for _, v := range vars {
		if strings.HasSuffix(v.name, "_API_URL") || strings.HasSuffix(v.name, "_API_KEY") {
			last = v.index
		}
		switch v.name {
		case urlVar:
			if v.value != wantURL {
				return yamlInsertion{}, fmt.Errorf("%s is already set to %s, not %s; change it by hand", urlVar, v.value, wantURL)
			}
			hasURL, own = true, v.index
		case keyVar:
			hasKey, own = true, v.index
		}
	}
	if own > 0 {
		last = own
	}
	keyValue := "${" + keyVar + ":?set " + keyVar + " to the sandbox key}"
	if stub {
		keyValue = "stub-key"
	}
	prefix, separator := "- ", "="
	anchor := env.Content[last-1]
	if env.Kind == yaml.MappingNode {
		prefix, separator = "", ": "
		anchor = env.Content[last-2]
	}
	pad, err := yamlLineIndent(data, anchor.Line)
	if err != nil {
		return yamlInsertion{}, err
	}
	insertion := yamlInsertion{parent: env, index: last}
	if !hasURL {
		insertion.lines = append(insertion.lines, pad+prefix+urlVar+separator+wantURL)
	}
	if add.apiKey && !hasKey {
		insertion.lines = append(insertion.lines, pad+prefix+keyVar+separator+keyValue)
	}
	return insertion, nil
}

// yamlInsertion puts lines (whole entries of parent) after parent's first
// index nodes.
type yamlInsertion struct {
	parent *yaml.Node
	index  int
	lines  []string
}

func parseYAMLMapping(data []byte) (*yaml.Node, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	if len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("the top level is not a mapping")
	}
	return &root, nil
}

// yamlLineIndent returns the leading spaces of a 1-based line.
func yamlLineIndent(data []byte, line int) (string, error) {
	lines := strings.Split(string(data), "\n")
	if line < 1 || line > len(lines) {
		return "", fmt.Errorf("line %d is out of range", line)
	}
	text := lines[line-1]
	return text[:len(text)-len(strings.TrimLeft(text, " "))], nil
}

func lastYAMLLine(n *yaml.Node) int {
	line := n.Line
	for _, c := range n.Content {
		line = max(line, lastYAMLLine(c))
	}
	return line
}

// insertYAML inserts the lines into data, leaving every other byte as it is.
// It applies the same insertions to root and fails unless the new text parses
// to exactly that document.
func insertYAML(data []byte, root *yaml.Node, insertions []yamlInsertion) ([]byte, error) {
	if len(insertions) == 0 {
		return data, nil
	}
	type textInsertion struct {
		after int
		lines []string
	}
	var texts []textInsertion
	for _, in := range insertions {
		if in.parent.Style&yaml.FlowStyle != 0 {
			return nil, fmt.Errorf("line %d: a one-line [...] or {...} block can't be extended; write one entry per line", in.parent.Line)
		}
		texts = append(texts, textInsertion{lastYAMLLine(in.parent.Content[in.index-1]), in.lines})
	}
	for _, in := range insertions {
		var added yaml.Node
		if err := yaml.Unmarshal([]byte(strings.Join(in.lines, "\n")), &added); err != nil {
			return nil, err
		}
		in.parent.Content = slices.Insert(in.parent.Content, in.index, added.Content[0].Content...)
	}
	sort.Slice(texts, func(i, j int) bool { return texts[i].after > texts[j].after })
	lines := strings.SplitAfter(string(data), "\n")
	for _, t := range texts {
		anchor := lines[t.after-1]
		eol := "\n"
		if strings.HasSuffix(anchor, "\r\n") {
			eol = "\r\n"
		}
		text := strings.Join(t.lines, eol)
		if strings.HasSuffix(anchor, "\n") {
			text += eol
		} else {
			lines[t.after-1] = anchor + eol
		}
		lines = slices.Insert(lines, t.after, text)
	}
	after := []byte(strings.Join(lines, ""))
	got, err := parseYAMLMapping(after)
	if err != nil {
		return nil, fmt.Errorf("the edited file would not parse: %w", err)
	}
	if !sameYAML(root, got) {
		return nil, fmt.Errorf("the edit would change more than the new entry; edit it by hand")
	}
	return after, nil
}

// sameYAML compares two documents, ignoring comments and positions.
func sameYAML(a, b *yaml.Node) bool {
	return a.Kind == b.Kind && a.ShortTag() == b.ShortTag() && a.Value == b.Value && a.Anchor == b.Anchor &&
		slices.EqualFunc(a.Content, b.Content, sameYAML)
}

// renameFile is os.Rename; tests replace it to fail partway.
var renameFile = os.Rename

// writePlannedFiles writes all the files or none: every new content is first
// written next to its target, then the files are swapped in, and a failed swap
// puts the already swapped ones back.
func writePlannedFiles(files []plannedFile) (err error) {
	temps := make([]string, 0, len(files))
	defer func() {
		for _, tmp := range temps {
			if rmErr := os.Remove(tmp); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				err = errors.Join(err, rmErr)
			}
		}
	}()
	for _, f := range files {
		mode := os.FileMode(0o644)
		if f.before != nil {
			info, err := os.Stat(f.path)
			if err != nil {
				return fmt.Errorf("nothing was changed: %w", err)
			}
			mode = info.Mode().Perm()
		}
		tmp := f.path + ".gh-optivem-tmp"
		temps = append(temps, tmp)
		if err := os.WriteFile(tmp, f.after, mode); err != nil {
			return fmt.Errorf("nothing was changed: can't write %s: %w", f.path, err)
		}
	}
	for i, f := range files {
		if err := renameFile(temps[i], f.path); err != nil {
			err = fmt.Errorf("can't write %s: %w", f.path, err)
			if undoErr := restoreFiles(files[:i]); undoErr != nil {
				return fmt.Errorf("%w; putting the files already written back failed too, check them with git:\n%w", err, undoErr)
			}
			return fmt.Errorf("nothing was changed: %w", err)
		}
	}
	return nil
}

func restoreFiles(files []plannedFile) error {
	var errs []error
	for _, f := range files {
		if f.before == nil {
			errs = append(errs, os.Remove(f.path))
			continue
		}
		errs = append(errs, os.WriteFile(f.path, f.before, 0o644))
	}
	return errors.Join(errs...)
}
