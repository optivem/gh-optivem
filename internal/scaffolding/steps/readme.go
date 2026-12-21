package steps

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/kernel/log"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/spec"
)

const (
	readmeFile            = "README.md"
	projectInfoHdr        = "## Project Info\n\n"
	workflowPath          = "/actions/workflows"
	githubBaseURL         = "https://github.com/"
	testLangFmt           = "- **Test language:** %s\n"
	badgeFmt              = "[![%s](%s/badge.svg)](%s)\n"
	acceptanceStage       = stageAcceptanceDockerCompose
	acceptanceStageLegacy = stageAcceptanceDockerCompose + "-legacy"
	commitStage           = "commit-stage"
)

func actionsBase(fullRepo string) string {
	return githubBaseURL + fullRepo + workflowPath
}

func writeProjectInfoCommon(info *strings.Builder, cfg *config.Config) {
	fmt.Fprintf(info, projectInfoHdr)
	fmt.Fprintf(info, "- **Owner:** %s\n", cfg.Owner)
	fmt.Fprintf(info, "- **System:** %s\n", cfg.SystemName)
}

func writeReadmeFile(dir, content string) {
	os.WriteFile(filepath.Join(dir, readmeFile), []byte(content), 0644)
}

func readmeFooter(licenseName, owner string) string {
	return fmt.Sprintf("## License\n\n%s\n\n## Contributors\n\n- [%s](%s%s)\n",
		licenseName, owner, githubBaseURL, owner)
}

// pipelineSection returns the Pipeline section of the scaffolded root README:
// which stages run out of the box and which need cloud setup. The Cloud setup
// subsection points at gh-optivem's guide (docs/cloud-setup.md); keep its
// heading, since the text above and init's cloud-gate warning link to it.
func pipelineSection(cfg *config.Config) string {
	gates := "`" + acceptanceStage + ".yml`"
	if cfg.IncludeLegacy {
		gates += " and `" + acceptanceStageLegacy + ".yml`"
	}
	return "## Pipeline\n\n" +
		"- **Works out of the box:** the commit stage and the Docker Compose acceptance gates (" + gates + "). " +
		"The gates run hourly on the GitHub runner, against the commit-stage images.\n" +
		"- **Needs GCP set up first:** the cloud acceptance stage (`acceptance-stage.yml`, run manually; it creates the release candidate), " +
		"QA (`qa-stage.yml`) and production (`prod-stage.yml`), which deploy to Google Cloud Run. See [Cloud setup](#cloud-setup). " +
		"QA and production can deploy with Docker Compose instead: uncomment the Docker Compose block in " +
		"`.github/workflows/_qa-stage.yml` and `_prod-stage.yml`.\n\n" +
		"### Cloud setup\n\n" +
		"Follow the [cloud setup guide](" + cloudSetupGuideURL + ") to take this repo to a green cloud acceptance run, QA and production " +
		"on your own Google Cloud project and Neon account, using `gh optivem cloud setup` (and `gh optivem cloud teardown` to remove it all again). " +
		"Until then, the cloud stages fail at their first GCP step.\n\n"
}

// docsSection returns the Documentation section for scaffolded repos that
// receive the /docs folder (monolith/multitier monorepos and multirepo roots).
// The Use Cases link points at the use case diagram inside the scaffolded use
// cases folder (use-cases-path).
func docsSection(cfg *config.Config) string {
	useCases := scaffoldedUseCasesPath(cfg.TemplatePath)
	if useCases == "" {
		useCases = projectconfig.DefaultUseCasesPath
	}
	return "## Documentation\n\n" +
		"- [Architecture](docs/architecture.md)\n" +
		"- [Use Cases](" + path.Join(useCases, spec.UseCaseDiagramFile) + ")\n" +
		"- [Use Case Narrative](docs/use-case-narrative.md)\n" +
		"- [Project Registration](docs/project-registration.md)\n\n"
}

// pipelineBadges returns badge [url, label] pairs for the shared pipeline stages.
// Only stages with a recurring trigger get a badge; dispatch-only stages (cloud
// acceptance, QA, prod) are left out. The legacy Docker Compose gate badge tracks addLegacyWorkflow:
// never without --include-legacy (the workflow is not scaffolded then).
func pipelineBadges(base string, cfg *config.Config) [][2]string {
	badges := [][2]string{
		{base + "/" + acceptanceStage + ".yml", acceptanceStage},
	}
	if cfg.IncludeLegacy {
		badges = append(badges, [2]string{base + "/" + acceptanceStageLegacy + ".yml", acceptanceStageLegacy})
	}
	return badges
}

// writeBadges emits one unfiltered badge per [url, label] item, so it shows the
// latest default-branch run whatever triggered it.
func writeBadges(b *strings.Builder, items [][2]string) {
	for _, item := range items {
		fmt.Fprintf(b, badgeFmt, item[1], item[0], item[0])
	}
}

// UpdateReadme generates README.md for the repo(s).
func UpdateReadme(cfg *config.Config) {
	log.Info("Generating README...")

	if cfg.Arch == "monolith" {
		if cfg.RepoStrategy == "monorepo" {
			badges := generateBadges(cfg)
			writeReadme(cfg.RepoDir, cfg.SystemName, badges, cfg)
		} else {
			writeMonolithMultirepoReadme(cfg)
		}
	} else if cfg.RepoStrategy == "monorepo" {
		badges := generateBadges(cfg)
		writeReadme(cfg.RepoDir, cfg.SystemName, badges, cfg)
	} else {
		writeMultitierMultirepoReadme(cfg)
	}

	log.Success("Generated README.md")
}

func writeReadme(repoDir, title, badges string, cfg *config.Config) {
	var info strings.Builder
	writeProjectInfoCommon(&info, cfg)
	fmt.Fprintf(&info, "- **Architecture:** %s\n", cfg.Arch)
	fmt.Fprintf(&info, "- **Repo strategy:** %s\n", cfg.RepoStrategy)
	if cfg.Arch == "monolith" {
		fmt.Fprintf(&info, "- **Language:** %s\n", cfg.Lang)
	} else {
		fmt.Fprintf(&info, "- **Backend language:** %s\n", cfg.BackendLang)
		fmt.Fprintf(&info, "- **Frontend language:** %s\n", cfg.FrontendLang)
	}
	if cfg.TestLang != cfg.EffectiveLang() {
		fmt.Fprintf(&info, testLangFmt, cfg.TestLang)
	}
	fmt.Fprintf(&info, "\n")

	content := fmt.Sprintf("# %s\n\n%s\n%s%s%s%s",
		title, badges, info.String(), pipelineSection(cfg), docsSection(cfg), readmeFooter(cfg.LicenseName(), cfg.Owner))
	writeReadmeFile(repoDir, content)
}

func writeMonolithMultirepoReadme(cfg *config.Config) {
	base := actionsBase(cfg.FullRepo)
	systemBase := actionsBase(cfg.SystemFullRepo)

	var badges strings.Builder
	writeBadges(&badges, [][2]string{
		{systemBase + "/commit-stage.yml", commitStage},
	})
	writeBadges(&badges, pipelineBadges(base, cfg))

	reposSection := fmt.Sprintf("## Repositories\n\n- [%s](%s%s) — System (%s)\n",
		cfg.SystemRepo, githubBaseURL, cfg.SystemFullRepo, cfg.Lang)

	var info strings.Builder
	writeProjectInfoCommon(&info, cfg)
	fmt.Fprintf(&info, "- **Architecture:** monolith\n")
	fmt.Fprintf(&info, "- **Repo strategy:** multirepo\n")
	fmt.Fprintf(&info, "- **Language:** %s\n", cfg.Lang)
	if cfg.TestLang != cfg.Lang {
		fmt.Fprintf(&info, testLangFmt, cfg.TestLang)
	}
	fmt.Fprintf(&info, "\n")

	content := fmt.Sprintf("# %s\n\n%s\n%s%s%s%s\n%s",
		cfg.SystemName, badges.String(), reposSection, info.String(), pipelineSection(cfg), docsSection(cfg), readmeFooter(cfg.LicenseName(), cfg.Owner))
	writeReadmeFile(cfg.RepoDir, content)

	writeComponentReadme(
		cfg.SystemRepoDir, cfg.SystemName, "System",
		cfg.SystemFullRepo, cfg.Lang, cfg.LicenseName(), cfg.Owner,
	)
}

func writeMultitierMultirepoReadme(cfg *config.Config) {
	bl, fl := cfg.BackendLang, cfg.FrontendLang
	base := actionsBase(cfg.FullRepo)
	backendBase := actionsBase(cfg.BackendFullRepo)
	frontendBase := actionsBase(cfg.FrontendFullRepo)

	var badges strings.Builder
	writeBadges(&badges, [][2]string{
		{backendBase + "/backend-commit-stage.yml", "backend-commit-stage"},
		{frontendBase + "/frontend-commit-stage.yml", "frontend-commit-stage"},
	})
	writeBadges(&badges, pipelineBadges(base, cfg))

	reposSection := fmt.Sprintf("## Repositories\n\n- [%s](%s%s) — Backend (%s)\n- [%s](%s%s) — Frontend (%s)\n",
		cfg.BackendRepo, githubBaseURL, cfg.BackendFullRepo, bl,
		cfg.FrontendRepo, githubBaseURL, cfg.FrontendFullRepo, fl)

	var info strings.Builder
	writeProjectInfoCommon(&info, cfg)
	fmt.Fprintf(&info, "- **Architecture:** multitier\n")
	fmt.Fprintf(&info, "- **Repo strategy:** multirepo\n")
	fmt.Fprintf(&info, "- **Backend language:** %s\n", cfg.BackendLang)
	fmt.Fprintf(&info, "- **Frontend language:** %s\n", cfg.FrontendLang)
	if cfg.TestLang != cfg.BackendLang {
		fmt.Fprintf(&info, testLangFmt, cfg.TestLang)
	}
	fmt.Fprintf(&info, "\n")

	content := fmt.Sprintf("# %s\n\n%s\n%s%s%s%s\n%s",
		cfg.SystemName, badges.String(), reposSection, info.String(), pipelineSection(cfg), docsSection(cfg), readmeFooter(cfg.LicenseName(), cfg.Owner))
	writeReadmeFile(cfg.RepoDir, content)

	writeComponentReadme(
		cfg.BackendRepoDir, cfg.SystemName, "Backend",
		cfg.BackendFullRepo, bl, cfg.LicenseName(), cfg.Owner,
	)
	writeComponentReadme(
		cfg.FrontendRepoDir, cfg.SystemName, "Frontend",
		cfg.FrontendFullRepo, fl, cfg.LicenseName(), cfg.Owner,
	)
}

func writeComponentReadme(repoDir, systemName, componentLabel, fullRepo, _, licenseName, owner string) {
	wfName := strings.ToLower(componentLabel) + "-commit-stage.yml"
	if componentLabel == "System" {
		wfName = "commit-stage.yml"
	}
	base := actionsBase(fullRepo)

	var badges strings.Builder
	writeBadges(&badges, [][2]string{
		{base + "/" + wfName, commitStage},
	})

	content := fmt.Sprintf("# %s — %s\n\n%s\n%s",
		systemName, componentLabel, badges.String(), readmeFooter(licenseName, owner))
	writeReadmeFile(repoDir, content)
}

func generateBadges(cfg *config.Config) string {
	base := actionsBase(cfg.FullRepo)

	var commitStages [][2]string
	if cfg.Arch == "monolith" {
		commitStages = [][2]string{
			{base + "/commit-stage.yml", commitStage},
		}
	} else {
		commitStages = [][2]string{
			{base + "/backend-commit-stage.yml", "backend-commit-stage"},
			{base + "/frontend-commit-stage.yml", "frontend-commit-stage"},
		}
	}

	var b strings.Builder
	writeBadges(&b, commitStages)
	writeBadges(&b, pipelineBadges(base, cfg))
	return b.String()
}
