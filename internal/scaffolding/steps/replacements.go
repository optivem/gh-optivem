package steps

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/kernel/log"
	"github.com/optivem/gh-optivem/internal/scaffolding/files"
	"github.com/optivem/gh-optivem/internal/scaffolding/templates"
)

const dockerComposePrefix = "docker-compose"

// ReplaceRepoReferences rewrites the handful of publisher-real strings that
// must point at the user's GitHub / GHCR / SonarCloud identity in the
// scaffolded repo. These stay in the template verbatim so the template's own
// CI continues to work; the scaffolder rewrites them per user at scaffold
// time.
//
// Everything else — .sln names, Java packages, compose project names, TS
// identifiers — is driven by the MyCompany / MyGreeter generic placeholders
// handled by ReplaceNamespaces and ReplaceSystemName.
func ReplaceRepoReferences(cfg *config.Config) {
	log.Info("Replacing repository references...")

	rewritePublisherRefs(cfg.RepoDir, cfg.Owner, cfg.FullRepo, cfg.OwnerLower)

	if cfg.RepoStrategy == "multirepo" {
		if cfg.Arch == "multitier" {
			rewritePublisherRefs(cfg.BackendRepoDir, cfg.Owner, cfg.BackendFullRepo, cfg.OwnerLower)
			rewritePublisherRefs(cfg.FrontendRepoDir, cfg.Owner, cfg.FrontendFullRepo, cfg.OwnerLower)
			templates.FixupMultirepoDockerCompose(
				cfg.RepoDir, cfg.Repo, cfg.FrontendRepo, cfg.BackendRepo,
			)
		} else {
			rewritePublisherRefs(cfg.SystemRepoDir, cfg.Owner, cfg.SystemFullRepo, cfg.OwnerLower)
			templates.FixupMonolithMultirepoDockerCompose(
				cfg.RepoDir, cfg.Repo, cfg.SystemRepo,
			)
		}
	}

	rewriteCleanupPackagesForAllRepos(cfg)

	if cfg.GhOptivemRef != "" {
		for _, dir := range collectRepoDirs(cfg) {
			pinInstallGhOptivem(dir, cfg.GhOptivemRef)
		}
	}

	log.Success("Repository reference replacement complete")
}

// installGhOptivemRE matches a `uses: optivem/actions/install-gh-optivem@...`
// line and the `with:` line under it (group 1: everything through `with:`).
var installGhOptivemRE = regexp.MustCompile(`(?m)^([ \t]*(?:- )?uses: optivem/actions/install-gh-optivem@\S+[ \t]*\r?\n([ \t]*)with:[ \t]*\r?\n)`)

// installGhOptivemUsesRE matches each `uses: optivem/actions/install-gh-optivem@`
// line (not a mention of it in a comment or description).
var installGhOptivemUsesRE = regexp.MustCompile(`(?m)^[ \t]*(?:- )?uses: optivem/actions/install-gh-optivem@`)

// pinInstallGhOptivem adds `ref: <ref>` to every install-gh-optivem step in
// repoDir's workflows and local actions, so the scaffolded app builds that
// gh-optivem ref instead of installing the latest release. gh-optivem's
// acceptance tests use it (--gh-optivem-ref): a config field the CLI under test
// writes must be read by that same CLI, not by an older release
// (optivem/gh-optivem#505). A step with no `with:` block, or none at all, is
// fatal: the pin would silently not apply.
func pinInstallGhOptivem(repoDir, ref string) {
	pinned := 0
	for _, sub := range []string{filepath.Join(".github", "workflows"), filepath.Join(".github", "actions")} {
		root := filepath.Join(repoDir, sub)
		if _, err := os.Stat(root); err != nil {
			continue
		}
		err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() || !(strings.HasSuffix(path, ".yml") || strings.HasSuffix(path, ".yaml")) {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			text := string(data)
			uses := len(installGhOptivemUsesRE.FindAllStringIndex(text, -1))
			if uses == 0 {
				return nil
			}
			out, n := pinInstallGhOptivemText(text, ref)
			if n != uses {
				log.Fatalf("%s: %d install-gh-optivem step(s), but only %d have a `with:` block directly under `uses:` to add `ref: %s` to", path, uses, n, ref)
			}
			pinned += n
			return os.WriteFile(path, []byte(out), info.Mode())
		})
		if err != nil {
			log.Fatalf("Pin install-gh-optivem to %s in %s: %v", ref, root, err)
		}
	}
	if pinned == 0 {
		log.Fatalf("--gh-optivem-ref %s: no install-gh-optivem step found in %s to pin", ref, repoDir)
	}
	log.Successf("Pinned %d install-gh-optivem step(s) in %s to gh-optivem %s", pinned, repoDir, ref)
}

// pinInstallGhOptivemText returns text with `ref: <ref>` added as the first
// input under each install-gh-optivem step's `with:`, and how many it pinned.
func pinInstallGhOptivemText(text, ref string) (string, int) {
	n := 0
	out := installGhOptivemRE.ReplaceAllStringFunc(text, func(m string) string {
		sub := installGhOptivemRE.FindStringSubmatch(m)
		n++
		nl := "\n"
		if strings.HasSuffix(m, "\r\n") {
			nl = "\r\n"
		}
		return m + sub[2] + "  ref: " + ref + nl
	})
	return out, n
}

// cleanupContainerPackagesRE matches each `container-packages:` input line in
// cleanup.yml (the cleanup-prereleases and cleanup-ghcr-orphan-manifests steps).
var cleanupContainerPackagesRE = regexp.MustCompile(`(?m)^(\s*container-packages:).*$`)

// rewriteCleanupPackagesForAllRepos points every scaffolded repo's cleanup.yml
// at the GHCR packages that repo itself publishes. Shop's cleanup.yml lists
// shop's seven packages (shop/monolith-system-java, ...), which do not exist in
// a scaffolded repo, and the cleanup actions fail hard on a configured package
// that is not in GHCR. A scaffolded image is ghcr.io/<owner>/<repo>/<role>, so
// its package is <repo>/<role>. A repo that publishes no image (the multirepo
// root, which holds only the system tests) gets an empty list.
func rewriteCleanupPackagesForAllRepos(cfg *config.Config) {
	switch {
	case cfg.Arch == "monolith" && cfg.RepoStrategy == "monorepo":
		rewriteCleanupPackages(cfg.RepoDir, cfg.Repo+"/system")
	case cfg.Arch == "monolith" && cfg.RepoStrategy == "multirepo":
		rewriteCleanupPackages(cfg.RepoDir)
		rewriteCleanupPackages(cfg.SystemRepoDir, cfg.SystemRepo+"/system")
	case cfg.Arch == "multitier" && cfg.RepoStrategy == "monorepo":
		rewriteCleanupPackages(cfg.RepoDir, cfg.Repo+"/backend", cfg.Repo+"/frontend")
	case cfg.Arch == "multitier" && cfg.RepoStrategy == "multirepo":
		rewriteCleanupPackages(cfg.RepoDir)
		rewriteCleanupPackages(cfg.BackendRepoDir, cfg.BackendRepo+"/backend")
		rewriteCleanupPackages(cfg.FrontendRepoDir, cfg.FrontendRepo+"/frontend")
	}
}

// rewriteCleanupPackages sets every container-packages input in repoDir's
// cleanup.yml to packages (lowercased, as GHCR names are). With no packages the
// value is ”, which the cleanup actions treat as "no Docker cleanup".
func rewriteCleanupPackages(repoDir string, packages ...string) {
	path := filepath.Join(repoDir, ".github", "workflows", Names.CleanupWf)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		log.Fatalf("Failed to read %s: %v", path, err)
	}
	value := "''"
	if len(packages) > 0 {
		value = strings.ToLower(strings.Join(packages, ","))
	}
	updated := cleanupContainerPackagesRE.ReplaceAllString(string(data), "${1} "+value)
	updated = cleanupPackagesToken(updated)
	if updated == string(data) {
		return
	}
	if err := os.WriteFile(path, []byte(updated), 0o644); err != nil {
		log.Fatalf("Failed to write %s: %v", path, err)
	}
	log.Successf("Cleanup packages: %s -> %s", path, value)
}

// cleanupPackagesTokenInput names, per cleanup action, the input that carries
// the token for its GHCR package API calls.
var cleanupPackagesTokenInput = map[string]string{
	"cleanup-prereleases":           "packages-token",
	"cleanup-ghcr-orphan-manifests": "token",
}

// cleanupUsesRE captures the action name of an optivem/actions `uses:` line.
var cleanupUsesRE = regexp.MustCompile(`^\s*(?:- )?uses: optivem/actions/([\w-]+)@`)

// cleanupPackagesToken gives each cleanup step that lists container-packages
// the GHCR_TOKEN secret for its package calls. A scaffolded repo pushes its
// images with GHCR_TOKEN, and on a personal account the repo's GITHUB_TOKEN gets
// a 404 on those packages (optivem/gh-optivem#505). GHCR_TOKEN is owner-wide,
// so it reads the packages in multirepo too. The release and tag cleanup keeps
// GITHUB_TOKEN. The input goes right under container-packages, same indent; a
// step that already sets it is left alone.
func cleanupPackagesToken(text string) string {
	lines := strings.SplitAfter(text, "\n")
	var out []string
	action := ""
	for i, line := range lines {
		out = append(out, line)
		if m := cleanupUsesRE.FindStringSubmatch(line); m != nil {
			action = m[1]
			continue
		}
		input, ok := cleanupPackagesTokenInput[action]
		if !ok || !cleanupContainerPackagesRE.MatchString(strings.TrimRight(line, "\r\n")) {
			continue
		}
		indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		if stepSetsInput(lines[i+1:], indent, input) {
			continue
		}
		nl := "\n"
		if strings.HasSuffix(line, "\r\n") {
			nl = "\r\n"
		}
		out = append(out, indent+input+": ${{ secrets.GHCR_TOKEN }}"+nl)
	}
	return strings.Join(out, "")
}

// stepSetsInput reports whether the `with:` inputs that follow (lines at
// indent) already set input.
func stepSetsInput(rest []string, indent, input string) bool {
	for _, l := range rest {
		if !strings.HasPrefix(l, indent) || strings.HasPrefix(strings.TrimPrefix(l, indent), " ") {
			return false
		}
		if strings.HasPrefix(strings.TrimPrefix(l, indent), input+":") {
			return true
		}
	}
	return false
}

// ReplaceNamespaces swaps the 6 company placeholder forms (MyCompany / myCompany
// / my-company / mycompany / my_company / MY_COMPANY) for the user's owner-name
// casings in file content, filenames, and directory names.
func ReplaceNamespaces(cfg *config.Config) {
	log.Info("Replacing company placeholders...")

	pairs := companyPlaceholderPairs(cfg.OwnerCasings)
	applyToAllRepos(cfg, pairs, "Company")

	log.Success("Company placeholder replacement complete")
}

// ReplaceSystemName swaps the 6 system placeholder forms (MyGreeter / myGreeter /
// my-greeter / mygreeter / my_greeter / MY_GREETER) for the user's system-name casings in
// file content, filenames, and directory names.
func ReplaceSystemName(cfg *config.Config) {
	log.Info("Replacing system placeholders...")

	pairs := systemPlaceholderPairs(cfg.SysNameCasings)
	applyToAllRepos(cfg, pairs, "System")

	log.Success("System placeholder replacement complete")
}

// ── Placeholder pair tables ────────────────────────────────────────────────

// companyPlaceholderPairs returns the 6 (placeholder, value) pairs for the
// company token. Order within the slice doesn't matter: the 6 forms share no
// common substring with each other or with any system form, so every pass is
// independent.
func companyPlaceholderPairs(c config.Casings) [][2]string {
	return [][2]string{
		{"MyCompany", c.Pascal},
		{"myCompany", c.Camel},
		{"my-company", c.Kebab},
		{"mycompany", c.Lower},
		{"my_company", c.Snake},
		{"MY_COMPANY", c.Screaming},
	}
}

// systemPlaceholderPairs returns the 6 (placeholder, value) pairs for the
// system token.
func systemPlaceholderPairs(c config.Casings) [][2]string {
	return [][2]string{
		{"MyGreeter", c.Pascal},
		{"myGreeter", c.Camel},
		{"my-greeter", c.Kebab},
		{"mygreeter", c.Lower},
		{"my_greeter", c.Snake},
		{"MY_GREETER", c.Screaming},
	}
}

// ── Generic placeholder application ────────────────────────────────────────

// applyToAllRepos applies the given placeholder pairs to every scaffolded
// repo dir (handles mono/multi-repo strategies). label is used in log output.
func applyToAllRepos(cfg *config.Config, pairs [][2]string, label string) {
	for _, repoDir := range collectRepoDirs(cfg) {
		if repoDir == "" {
			continue
		}
		applyPlaceholderPairs(repoDir, pairs, label)
	}
}

// applyPlaceholderPairs rewrites directories, filenames, and file contents in
// that order for every pair. The three passes are independent (each does its
// own filepath walk), so the order is a readability choice rather than a
// correctness constraint; outside-in matches how a human would rename things
// by hand.
func applyPlaceholderPairs(repoDir string, pairs [][2]string, label string) {
	// 1. Directories (bottom-up inside RenameDirsInTree).
	for _, p := range pairs {
		n, err := files.RenameDirsInTree(repoDir, p[0], p[1])
		if err != nil {
			log.Fatalf("%s dirs: %s -> %s: %v", label, p[0], p[1], err)
		}
		if n > 0 {
			log.Successf("%s dirs: %s -> %s (%d renamed)", label, p[0], p[1], n)
		}
	}
	// 2. Filenames.
	for _, p := range pairs {
		if n := files.RenameFilesInTree(repoDir, p[0], p[1]); n > 0 {
			log.Successf("%s files: %s -> %s (%d renamed)", label, p[0], p[1], n)
		}
	}
	// 3. File contents across all non-binary text files and Dockerfiles.
	for _, p := range pairs {
		n := files.ReplaceInTree(repoDir, p[0], p[1], nil)
		n += files.ReplaceInDockerfiles(repoDir, p[0], p[1])
		if n > 0 {
			log.Successf("%s content: %s -> %s (%d files)", label, p[0], p[1], n)
		}
	}
}

// ── Publisher-real hardcoded rewrites ──────────────────────────────────────

// rewritePublisherRefs applies the handful of one-off rewrites that point at
// optivem's real GitHub/GHCR/SonarCloud/npm identity. These are not part of
// the MyCompany/MyGreeter placeholder system — the template uses real identifiers
// so its own CI works, and the scaffolder projects them onto the user here.
func rewritePublisherRefs(repoDir, owner, fullRepo, ownerLower string) {
	repoOnly := fullRepo
	if i := strings.Index(fullRepo, "/"); i != -1 {
		repoOnly = fullRepo[i+1:]
	}
	underscoreFull := strings.ReplaceAll(fullRepo, "/", "_")

	// 1. optivem/greeter -> owner/repo (github.com URLs and ghcr.io image paths).
	n := files.ReplaceInTree(repoDir, "optivem/greeter", fullRepo, nil)
	n += files.ReplaceInDockerfiles(repoDir, "optivem/greeter", fullRepo)
	log.Successf("Publisher: optivem/greeter -> %s (%d files)", fullRepo, n)

	// 2. SonarCloud projectKey underscore form.
	if n := files.ReplaceInTree(repoDir, "optivem_greeter", underscoreFull, nil); n > 0 {
		log.Successf("Sonar key: optivem_greeter -> %s (%d files)", underscoreFull, n)
	}

	// 3. SonarCloud organization (3 syntactic forms).
	for _, pair := range [][2]string{
		{"'sonar.organization', 'optivem'", "'sonar.organization', '" + ownerLower + "'"},
		{`/o:"optivem"`, `/o:"` + ownerLower + `"`},
		{"-Dsonar.organization=optivem", "-Dsonar.organization=" + ownerLower},
	} {
		files.ReplaceInTree(repoDir, pair[0], pair[1], nil)
	}

	// 4. SonarCloud projectName "greeter-" prefix (no owner_ prefix — unlike
	// projectKey, which pass 2 handles).
	for _, pair := range [][2]string{
		{"-Dsonar.projectName=greeter-", "-Dsonar.projectName=" + repoOnly + "-"},
		{`/n:"greeter-`, `/n:"` + repoOnly + `-`},
		{"'sonar.projectName', 'greeter-", "'sonar.projectName', '" + repoOnly + "-"},
	} {
		files.ReplaceInTree(repoDir, pair[0], pair[1], nil)
	}

	// 5. Dedupe sonar component suffix when the multirepo repo name already
	// encodes the component (e.g. "<base>-backend" would otherwise produce
	// "<base>-backend-backend").
	for _, suffix := range []string{"-backend", "-frontend", "-system"} {
		if strings.HasSuffix(repoOnly, suffix) {
			if n := files.ReplaceInTree(repoDir, repoOnly+suffix, repoOnly, nil); n > 0 {
				log.Successf("Sonar suffix: deduped %s (%d files)", suffix, n)
			}
		}
	}

	// 6. Problem-details "type" URI host. example.com is RFC 2606-reserved —
	// stays a safe stub under the user's owner-scoped placeholder.
	if n := files.ReplaceInTree(repoDir, "api.optivem.com", "api."+ownerLower+".example.com", nil); n > 0 {
		log.Successf("Publisher: api.optivem.com -> api.%s.example.com (%d files)", ownerLower, n)
	}

	// 7. npm package name @optivem/greeter-system-test (still present in stale
	// package-lock.json files from the pre-rename template state).
	if n := files.ReplaceInTree(repoDir, "@optivem/greeter-system-test", "@"+ownerLower+"/"+repoOnly+"-system-test", []string{".json"}); n > 0 {
		log.Successf("Publisher: npm name -> @%s/%s-system-test (%d files)", ownerLower, repoOnly, n)
	}

	// 8. Stale frontend package-lock.json name.
	if n := files.ReplaceInTree(repoDir, "optivem-greeter-frontend", repoOnly+"-frontend", []string{".json"}); n > 0 {
		log.Successf("Publisher: frontend pkg name -> %s-frontend (%d files)", repoOnly, n)
	}

	// 9. package.json author field (publisher-real capital-case attribution).
	rewritePackageJSONAuthor(repoDir, owner)

	verifyActionsReferencesIntact(repoDir)
	lowercaseDockerComposeImages(repoDir)
}

// rewritePackageJSONAuthor replaces "author": "Optivem" with the user's owner
// string, case-preserved. Walks only package.json files.
func rewritePackageJSONAuthor(repoDir, owner string) {
	filepath.Walk(repoDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || files.IsGitDir(path) {
			return nil
		}
		if info.Name() != "package.json" {
			return nil
		}
		files.ReplaceInFile(path, `"author": "Optivem"`, `"author": "`+owner+`"`)
		return nil
	})
}

// ── Safety + cosmetic passes ───────────────────────────────────────────────

// collectRepoDirs returns every on-disk repo path that participates in this
// scaffold (root + any multirepo companions). Zero-value entries (unused for
// the current strategy) are preserved and filtered by callers.
func collectRepoDirs(cfg *config.Config) []string {
	repoDirs := []string{cfg.RepoDir}
	if cfg.RepoStrategy == "multirepo" {
		if cfg.Arch == "multitier" {
			repoDirs = append(repoDirs, cfg.BackendRepoDir, cfg.FrontendRepoDir)
		} else {
			repoDirs = append(repoDirs, cfg.SystemRepoDir)
		}
	}
	return repoDirs
}

// verifyActionsReferencesIntact ensures optivem/actions references weren't
// corrupted by the preceding replacement passes.
func verifyActionsReferencesIntact(repoDir string) {
	wfDir := filepath.Join(repoDir, ".github", "workflows")
	info, err := os.Stat(wfDir)
	if err != nil || !info.IsDir() {
		return
	}
	entries, _ := os.ReadDir(wfDir)
	actionsFound := false
	ymlCount := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".yml") {
			continue
		}
		ymlCount++
		data, readErr := os.ReadFile(filepath.Join(wfDir, e.Name()))
		if readErr != nil {
			continue
		}
		if strings.Contains(string(data), "optivem/actions") {
			actionsFound = true
			break
		}
	}
	if ymlCount == 0 {
		log.Warn("Safety check: no workflow files found (templates may be missing from shop)")
		return
	}
	if !actionsFound {
		log.Fatalf("Safety check failed: optivem/actions references were corrupted in %s!", repoDir)
	}
	log.Successf("Safety check passed: optivem/actions references intact in %s", repoDir)
}

// lowercaseDockerComposeImages normalizes ghcr.io image URLs to lowercase
// (ghcr requires lowercase owner/repo segments, but users often type their
// owner name with mixed case).
func lowercaseDockerComposeImages(repoDir string) {
	filepath.Walk(repoDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || files.IsGitDir(path) {
			return nil
		}
		if !isDockerComposeYml(info.Name()) {
			return nil
		}
		lowercaseImagesInFile(path)
		return nil
	})
	log.Success("Docker-compose image URLs lowercased")
}

func isDockerComposeYml(name string) bool {
	return strings.Contains(name, dockerComposePrefix) && strings.HasSuffix(name, ".yml")
}

func lowercaseImagesInFile(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	lines := strings.Split(string(data), "\n")
	changed := false
	for i, line := range lines {
		lowered, ok := lowercaseGhcrImageLine(line)
		if ok && lowered != line {
			lines[i] = lowered
			changed = true
		}
	}
	if changed {
		os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0644)
	}
}

func lowercaseGhcrImageLine(line string) (string, bool) {
	if !strings.Contains(line, "image:") || !strings.Contains(line, "ghcr.io") {
		return line, false
	}
	idx := strings.Index(line, "image:")
	return line[:idx+6] + strings.ToLower(line[idx+6:]), true
}
