// config_external_system.go holds `gh optivem config check-external-system`:
// the story flow's external-system registration check, runnable without a
// story.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/process/actions"
	"github.com/optivem/gh-optivem/internal/atdd/process/configcheck"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func newConfigCheckExternalSystemCmd() *cobra.Command {
	var allConfigs bool
	cmd := &cobra.Command{
		Use:   "check-external-system <name>",
		Short: "Check that an external system is registered in gh-optivem.yaml",
		Long: `Run the check a story runs as validate-external-systems-registered, without a
story: <name> (any case) is a key under external-systems: and the external
driver port (system-test.paths.external-system-driver-port) is configured.

Exits 0 when the system is registered, non-zero naming every missing piece
otherwise. The guide to onboard a new external system is
docs/onboard-external-system.md.`,
		Example: `  gh optivem config check-external-system email
  gh optivem -c ./gh-optivem-monolith-java.yaml config check-external-system email
  gh optivem config check-external-system email --all-configs`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			if allConfigs {
				exitOnError(runConfigCheckExternalSystemAll(os.Stdout, ".", args[0]))
				return
			}
			path, _ := projectconfig.ResolvePath(projectConfigPath)
			exitOnError(runConfigCheckExternalSystem(os.Stdout, path, args[0]))
		},
	}
	cmd.Flags().BoolVar(&allConfigs, "all-configs", false, allConfigsFlagUsage+" (kind: component configs hold no external systems and are left out)")
	return cmd
}

// runConfigCheckExternalSystem checks one config.
func runConfigCheckExternalSystem(out io.Writer, path, name string) error {
	cfg, err := configcheck.LoadFromPathAnySchemaVersion(path)
	if err != nil {
		return err
	}
	if cfg.IsComponent() {
		return fmt.Errorf("%s declares kind: %s, which holds no external systems; name a kind: %s config with --config", path, projectconfig.KindComponent, projectconfig.KindSystem)
	}
	if err := actions.CheckExternalSystemRegistered(cfg, name); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	fmt.Fprintf(out, "%s: external system %s is registered\n", path, name)
	return nil
}

// runConfigCheckExternalSystemAll checks every config in dir that can hold
// external systems. A config that does not load is kept, so its error is
// reported.
func runConfigCheckExternalSystemAll(out io.Writer, dir, name string) error {
	if err := checkAllConfigsFlag(); err != nil {
		return err
	}
	configs, err := discoverAllConfigs(dir, true)
	if err != nil {
		return err
	}
	var checked []string
	for _, path := range configs {
		if cfg, err := configcheck.LoadFromPathAnySchemaVersion(path); err == nil && cfg.IsComponent() {
			fmt.Fprintf(out, "%s: skipped, kind: %s holds no external systems\n", path, projectconfig.KindComponent)
			continue
		}
		checked = append(checked, path)
	}
	if len(checked) == 0 {
		return fmt.Errorf("no kind: %s config among the %d %s in %s, so nothing to check", projectconfig.KindSystem, len(configs), allConfigsGlob, dir)
	}
	return printConfigSummary(out, "config check-external-system", fanOutConfigs(out, checked, func(path string) error {
		return runConfigCheckExternalSystem(out, path, name)
	}))
}
