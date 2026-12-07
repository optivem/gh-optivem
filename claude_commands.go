// claude_commands.go implements `gh optivem claude` subcommands for managing
// Claude Code commands and configuration globally.
//
// install   — writes embedded command files to ~/.claude/commands/ (generic skills come from the plugin: claude plugin install optivem@claude-skills)
// configure — merges embedded settings.json and CLAUDE.md into ~/.claude/ non-destructively
// setup     — runs install then configure
// check     — reports drift between embedded assets and ~/.claude/ (read-only)
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	claudeassets "github.com/optivem/gh-optivem/internal/claude/assets"
)

// claudeDirName is the global Claude Code config directory under the user's home.
const claudeDirName = ".claude"

// claudePluginInstallCmd installs the optivem Claude Code plugin, which ships
// the generic skills (/optivem:commit, /optivem:create-issue, ...).
const claudePluginInstallCmd = "claude plugin install optivem@claude-skills"

// claudeMarketplaceAddCmd adds the claude-skills marketplace; it must run
// before claudePluginInstallCmd on a machine that does not know it yet.
const claudeMarketplaceAddCmd = "claude plugin marketplace add optivem/claude-skills"

// pluginReplacedCommands are the command files (in ~/.claude/commands/) that
// older gh-optivem versions installed and the optivem plugin now replaces.
// `claude check` reports any that are still present; nothing ever deletes them.
var pluginReplacedCommands = []string{
	"check-actions.md",
	"commit.md",
	"coordinate-plans.md",
	"create-issue.md",
	"create-plan.md",
	"execute-plan.md",
	"explain-plan.md",
	"fix-bug.md",
	"fix-sonar-warnings.md",
	"issue-triager.md",
	"refine-plan.md",
	"review-plan.md",
	"solve-issues.md",
	"sync.md",
}

// leftoverPluginCommands returns the plugin-replaced command files that exist
// in commandsDir (read-only).
func leftoverPluginCommands(commandsDir string) ([]string, error) {
	var found []string
	for _, name := range pluginReplacedCommands {
		path := filepath.Join(commandsDir, name)
		_, err := os.Stat(path)
		switch {
		case err == nil:
			found = append(found, name)
		case errors.Is(err, os.ErrNotExist):
		default:
			return nil, fmt.Errorf("stat %s: %w", path, err)
		}
	}
	return found, nil
}

func newClaudeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "claude",
		Short: "Manage global Claude Code commands and configuration",
	}
	cmd.AddCommand(
		newClaudeInstallCmd(),
		newClaudeConfigureCmd(),
		newClaudeSetupCmd(),
		newClaudeCheckCmd(),
	)
	return cmd
}

func newClaudeInstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "install",
		Short: "Install Optivem Claude commands to ~/.claude/commands/",
		Long: `Copy the embedded Optivem Claude slash commands into ~/.claude/commands/.

The generic skills (commit, create-issue, fix-bug, solve-issues, ...) are
shipped by the optivem Claude Code plugin, not by this command. Add the marketplace, then install it:

  ` + claudeMarketplaceAddCmd + `
  ` + claudePluginInstallCmd + `

Files already up to date are skipped. Changed files are overwritten.
New files are added. Prints a summary of what changed. Never deletes files:
old copies of plugin-replaced commands are reported by 'claude check'.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runClaudeInstall()
		},
	}
}

func newClaudeConfigureCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "configure",
		Short: "Merge Optivem settings and CLAUDE.md rules into ~/.claude/ (non-destructive)",
		Long: `Merge Optivem Claude configuration into your global ~/.claude/ directory.

settings.json: unions the permissions.allow list and adds any hook event
types and env variables not already present — never removes or overrides
entries you have set yourself.

CLAUDE.md: appends sections not already present in your ~/.claude/CLAUDE.md —
never overwrites or removes existing content.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runClaudeConfigure()
		},
	}
}

func newClaudeSetupCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "setup",
		Short: "Install commands and merge configuration (runs install then configure)",
		Long: `Run 'claude install' then 'claude configure'.

The generic skills come from the optivem Claude Code plugin; add the marketplace, then install it:

  ` + claudeMarketplaceAddCmd + `
  ` + claudePluginInstallCmd,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := runClaudeInstall(); err != nil {
				return err
			}
			return runClaudeConfigure()
		},
	}
}

func newClaudeCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check",
		Short: "Report drift between embedded Optivem commands/config and ~/.claude/ (read-only)",
		Long: `Compare the embedded Optivem assets against your global ~/.claude/ and
report differences without writing anything.

For each embedded slash command, reports whether it is missing from
~/.claude/commands/, differs in content, or is in sync. Then reports whether
settings.json is missing any Optivem permissions/hooks and whether CLAUDE.md
is missing any Optivem rule sections.

Also lists any leftover copies in ~/.claude/commands/ of the commands the
optivem plugin replaces ("replaced by the optivem plugin: remove"); delete
them by hand, since they duplicate the plugin skills. Install the plugin with:

  ` + claudeMarketplaceAddCmd + `
  ` + claudePluginInstallCmd + `

Exits non-zero when any drift is found, so it can gate CI. Run
'gh optivem claude setup' to bring ~/.claude/ back in sync.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runClaudeCheck()
		},
	}
}

func runClaudeInstall() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}
	destDir := filepath.Join(home, claudeDirName, "commands")
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return fmt.Errorf("create %s: %w", destDir, err)
	}

	entries, err := fs.ReadDir(claudeassets.FS, "commands")
	if err != nil {
		return fmt.Errorf("read embedded commands: %w", err)
	}

	added, updated, skipped := 0, 0, 0
	for _, entry := range entries {
		verb, err := processCommandEntry(destDir, entry)
		if err != nil {
			return err
		}
		switch verb {
		case "added":
			fmt.Printf("  Added:   %s\n", entry.Name())
			added++
		case "updated":
			fmt.Printf("  Updated: %s\n", entry.Name())
			updated++
		default:
			skipped++
		}
	}
	fmt.Printf("Commands: %d added, %d updated, %d already up to date\n", added, updated, skipped)
	return nil
}

// processCommandEntry installs or skips one embedded command file into destDir.
// Returns "added", "updated", or "" (skip) for non-dir entries; dirs return "".
func processCommandEntry(destDir string, entry fs.DirEntry) (string, error) {
	if entry.IsDir() {
		return "", nil
	}
	content, err := fs.ReadFile(claudeassets.FS, "commands/"+entry.Name())
	if err != nil {
		return "", fmt.Errorf("read embedded command %s: %w", entry.Name(), err)
	}
	dest := filepath.Join(destDir, entry.Name())
	existing, readErr := os.ReadFile(dest)
	switch {
	case readErr == nil && bytes.Equal(existing, content):
		return "", nil
	case readErr == nil:
		if err := os.WriteFile(dest, content, 0644); err != nil {
			return "", fmt.Errorf("write %s: %w", dest, err)
		}
		return "updated", nil
	default:
		if err := os.WriteFile(dest, content, 0644); err != nil {
			return "", fmt.Errorf("write %s: %w", dest, err)
		}
		return "added", nil
	}
}

// checkCommandEntry compares one embedded command file against the installed copy.
// Returns "missing", "differs", "ok", or "" for directory entries.
func checkCommandEntry(commandsDir string, entry fs.DirEntry) (string, error) {
	if entry.IsDir() {
		return "", nil
	}
	content, err := fs.ReadFile(claudeassets.FS, "commands/"+entry.Name())
	if err != nil {
		return "", fmt.Errorf("read embedded command %s: %w", entry.Name(), err)
	}
	dest := filepath.Join(commandsDir, entry.Name())
	existing, readErr := os.ReadFile(dest)
	switch {
	case errors.Is(readErr, os.ErrNotExist):
		return "missing", nil
	case readErr != nil:
		return "", fmt.Errorf("read %s: %w", dest, readErr)
	case !bytes.Equal(existing, content):
		return "differs", nil
	default:
		return "ok", nil
	}
}

func runClaudeConfigure() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}
	claudeDir := filepath.Join(home, claudeDirName)
	if err := os.MkdirAll(claudeDir, 0755); err != nil {
		return fmt.Errorf("create %s: %w", claudeDir, err)
	}
	if err := mergeClaudeSettings(claudeDir); err != nil {
		return err
	}
	return mergeClaudeMD(claudeDir)
}

func runClaudeCheck() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}
	claudeDir := filepath.Join(home, claudeDirName)
	drift := false

	// Commands
	commandsDir := filepath.Join(claudeDir, "commands")
	entries, err := fs.ReadDir(claudeassets.FS, "commands")
	if err != nil {
		return fmt.Errorf("read embedded commands: %w", err)
	}
	missing, differs, inSync := 0, 0, 0
	for _, entry := range entries {
		status, err := checkCommandEntry(commandsDir, entry)
		if err != nil {
			return err
		}
		switch status {
		case "missing":
			fmt.Printf("  missing: %s\n", entry.Name())
			missing++
			drift = true
		case "differs":
			fmt.Printf("  differs: %s\n", entry.Name())
			differs++
			drift = true
		case "ok":
			inSync++
		}
	}
	fmt.Printf("Commands: %d missing, %d differ, %d in sync\n", missing, differs, inSync)

	// Leftover copies of commands the optivem plugin replaces
	leftovers, err := leftoverPluginCommands(commandsDir)
	if err != nil {
		return err
	}
	for _, name := range leftovers {
		fmt.Printf("  %s: replaced by the optivem plugin: remove\n", name)
	}
	if len(leftovers) > 0 {
		fmt.Printf("Leftover commands: %d (install the plugin with `%s`, then delete these from %s)\n", len(leftovers), claudePluginInstallCmd, commandsDir)
		drift = true
	}

	// settings.json
	settingsDrift, err := claudeSettingsDrift(claudeDir)
	if err != nil {
		return err
	}
	if settingsDrift {
		fmt.Println("settings.json: drift (missing Optivem permissions and/or hooks)")
		drift = true
	} else {
		fmt.Println("settings.json: in sync")
	}

	// CLAUDE.md
	mdMissing, err := claudeMDMissingHeaders(claudeDir)
	if err != nil {
		return err
	}
	if len(mdMissing) > 0 {
		fmt.Printf("CLAUDE.md: missing %d section(s)\n", len(mdMissing))
		for _, h := range mdMissing {
			fmt.Printf("  %s\n", h)
		}
		drift = true
	} else {
		fmt.Println("CLAUDE.md: in sync")
	}

	if drift {
		fmt.Println("\nDrift detected. Run `gh optivem claude setup` to sync ~/.claude/.")
		return errors.New("global ~/.claude differs from embedded Optivem assets")
	}
	fmt.Println("\n~/.claude is in sync with embedded Optivem assets.")
	return nil
}

// claudeSettingsDrift reports whether merging the embedded settings.json into
// the user's ~/.claude/settings.json would change anything (read-only: the
// merge runs on a freshly parsed copy that is never written back). A missing
// user file counts as drift.
func claudeSettingsDrift(claudeDir string) (bool, error) {
	embeddedData, err := fs.ReadFile(claudeassets.FS, "config/settings.json")
	if err != nil {
		return false, fmt.Errorf("read embedded settings.json: %w", err)
	}
	var embedded map[string]interface{}
	if err := json.Unmarshal(embeddedData, &embedded); err != nil {
		return false, fmt.Errorf("parse embedded settings.json: %w", err)
	}

	settingsPath := filepath.Join(claudeDir, "settings.json")
	existingData, readErr := os.ReadFile(settingsPath)
	if errors.Is(readErr, os.ErrNotExist) {
		return true, nil
	}
	if readErr != nil {
		return false, fmt.Errorf("read %s: %w", settingsPath, readErr)
	}

	var user map[string]interface{}
	if err := json.Unmarshal(existingData, &user); err != nil {
		return false, fmt.Errorf("parse %s: %w", settingsPath, err)
	}
	return claudeSettingsMerge(user, embedded), nil
}

// claudeMDMissingHeaders returns the ## header lines from the embedded
// CLAUDE.md that are absent from the user's ~/.claude/CLAUDE.md.
func claudeMDMissingHeaders(claudeDir string) ([]string, error) {
	embeddedData, err := fs.ReadFile(claudeassets.FS, "config/CLAUDE.md")
	if err != nil {
		return nil, fmt.Errorf("read embedded CLAUDE.md: %w", err)
	}
	mdPath := filepath.Join(claudeDir, "CLAUDE.md")
	existingData, readErr := os.ReadFile(mdPath)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", mdPath, readErr)
	}

	headers := make([]string, 0)
	for _, section := range claudeMDMissingSections(string(existingData), string(embeddedData)) {
		for _, line := range strings.Split(section, "\n") {
			if strings.HasPrefix(line, "## ") {
				headers = append(headers, strings.TrimSpace(line))
				break
			}
		}
	}
	return headers, nil
}

func mergeClaudeSettings(claudeDir string) error {
	embeddedData, err := fs.ReadFile(claudeassets.FS, "config/settings.json")
	if err != nil {
		return fmt.Errorf("read embedded settings.json: %w", err)
	}
	var embedded map[string]interface{}
	if err := json.Unmarshal(embeddedData, &embedded); err != nil {
		return fmt.Errorf("parse embedded settings.json: %w", err)
	}

	settingsPath := filepath.Join(claudeDir, "settings.json")
	existingData, readErr := os.ReadFile(settingsPath)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", settingsPath, readErr)
	}

	var user map[string]interface{}
	if readErr == nil {
		if err := json.Unmarshal(existingData, &user); err != nil {
			return fmt.Errorf("parse %s: %w", settingsPath, err)
		}
	} else {
		user = map[string]interface{}{}
	}

	changed := claudeSettingsMerge(user, embedded)
	if !changed && readErr == nil {
		fmt.Println("settings.json: already up to date")
		return nil
	}

	out, err := json.MarshalIndent(user, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal settings.json: %w", err)
	}
	if err := os.WriteFile(settingsPath, append(out, '\n'), 0644); err != nil {
		return fmt.Errorf("write %s: %w", settingsPath, err)
	}
	if readErr == nil {
		fmt.Println("settings.json: updated")
	} else {
		fmt.Println("settings.json: created")
	}
	return nil
}

// claudeSettingsMerge unions permissions.allow entries and adds missing hook
// event keys and env variables from src into dst. Returns true if dst was modified.
//
// Hooks are merged on Windows only: the embedded Stop/Notification hooks play
// Windows system sounds through `powershell`, which does not exist on
// Linux/macOS (e.g. the devcontainer), where they would fail on every stop.
func claudeSettingsMerge(dst, src map[string]interface{}) bool {
	permsChanged := mergePermissionsAllow(dst, src)
	hooksChanged := false
	if runtime.GOOS == "windows" {
		hooksChanged = mergeHookEvents(dst, src)
	}
	envChanged := mergeEnv(dst, src)
	return permsChanged || hooksChanged || envChanged
}

// mergePermissionsAllow unions permissions.allow entries from src into dst.
func mergePermissionsAllow(dst, src map[string]interface{}) bool {
	srcPerms, _ := src["permissions"].(map[string]interface{})
	srcAllow, _ := srcPerms["allow"].([]interface{})
	if len(srcAllow) == 0 {
		return false
	}
	dstPerms, _ := dst["permissions"].(map[string]interface{})
	if dstPerms == nil {
		dstPerms = map[string]interface{}{}
		dst["permissions"] = dstPerms
	}
	dstAllow, _ := dstPerms["allow"].([]interface{})
	seen := make(map[string]bool, len(dstAllow))
	for _, v := range dstAllow {
		if s, ok := v.(string); ok {
			seen[s] = true
		}
	}
	changed := false
	for _, v := range srcAllow {
		if s, ok := v.(string); ok && !seen[s] {
			dstAllow = append(dstAllow, s)
			seen[s] = true
			changed = true
		}
	}
	if changed {
		dstPerms["allow"] = dstAllow
	}
	return changed
}

// mergeEnv adds env variables from src not already set in dst; a value the
// user has set (e.g. a different CLAUDE_CODE_SUBAGENT_MODEL) is kept.
func mergeEnv(dst, src map[string]interface{}) bool {
	srcEnv, _ := src["env"].(map[string]interface{})
	if len(srcEnv) == 0 {
		return false
	}
	dstEnv, _ := dst["env"].(map[string]interface{})
	if dstEnv == nil {
		dstEnv = map[string]interface{}{}
		dst["env"] = dstEnv
	}
	changed := false
	for k, v := range srcEnv {
		if _, ok := dstEnv[k]; !ok {
			dstEnv[k] = v
			changed = true
		}
	}
	return changed
}

// mergeHookEvents adds hook event types from src not already present in dst.
func mergeHookEvents(dst, src map[string]interface{}) bool {
	srcHooks, _ := src["hooks"].(map[string]interface{})
	if len(srcHooks) == 0 {
		return false
	}
	dstHooks, _ := dst["hooks"].(map[string]interface{})
	if dstHooks == nil {
		dstHooks = map[string]interface{}{}
		dst["hooks"] = dstHooks
	}
	changed := false
	for event, entry := range srcHooks {
		if _, ok := dstHooks[event]; !ok {
			dstHooks[event] = entry
			changed = true
		}
	}
	return changed
}

func mergeClaudeMD(claudeDir string) error {
	embeddedData, err := fs.ReadFile(claudeassets.FS, "config/CLAUDE.md")
	if err != nil {
		return fmt.Errorf("read embedded CLAUDE.md: %w", err)
	}

	mdPath := filepath.Join(claudeDir, "CLAUDE.md")
	existingData, readErr := os.ReadFile(mdPath)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", mdPath, readErr)
	}

	userContent := string(existingData) // empty string when file doesn't exist
	toAppend := claudeMDMissingSections(userContent, string(embeddedData))
	if len(toAppend) == 0 {
		fmt.Println("CLAUDE.md: already up to date")
		return nil
	}

	var buf strings.Builder
	buf.WriteString(userContent)
	if userContent != "" && !strings.HasSuffix(userContent, "\n") {
		buf.WriteByte('\n')
	}
	if userContent != "" {
		buf.WriteByte('\n')
	}
	for i, section := range toAppend {
		if i > 0 {
			buf.WriteByte('\n')
		}
		buf.WriteString(section)
		if !strings.HasSuffix(section, "\n") {
			buf.WriteByte('\n')
		}
	}

	if err := os.WriteFile(mdPath, []byte(buf.String()), 0644); err != nil {
		return fmt.Errorf("write %s: %w", mdPath, err)
	}
	if readErr == nil {
		fmt.Printf("CLAUDE.md: appended %d section(s)\n", len(toAppend))
	} else {
		fmt.Printf("CLAUDE.md: created with %d section(s)\n", len(toAppend))
	}
	return nil
}

// mdHeaders returns the set of ## header lines (trimmed) found in text.
func mdHeaders(text string) map[string]bool {
	headers := make(map[string]bool)
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "## ") {
			headers[strings.TrimSpace(line)] = true
		}
	}
	return headers
}

// mdSection is one ## header and its body (including the header line) as
// found in a CLAUDE.md-style document.
type mdSection struct {
	header string
	body   string
}

// splitMDSections splits src into its ## sections, in order.
func splitMDSections(src string) []mdSection {
	var sections []mdSection
	var current strings.Builder
	var currentHeader string

	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(line, "## ") {
			if currentHeader != "" {
				sections = append(sections, mdSection{header: currentHeader, body: strings.TrimRight(current.String(), "\n")})
				current.Reset()
			}
			currentHeader = strings.TrimSpace(line)
		}
		if currentHeader != "" {
			current.WriteString(line)
			current.WriteByte('\n')
		}
	}
	if currentHeader != "" && current.Len() > 0 {
		sections = append(sections, mdSection{header: currentHeader, body: strings.TrimRight(current.String(), "\n")})
	}
	return sections
}

// claudeMDMissingSections returns the ## sections from src that are not
// already present in dst, matched by the ## header line.
func claudeMDMissingSections(dst, src string) []string {
	dstHeaders := mdHeaders(dst)

	var sections []string
	for _, sec := range splitMDSections(src) {
		if !dstHeaders[sec.header] {
			sections = append(sections, sec.body)
		}
	}
	return sections
}
