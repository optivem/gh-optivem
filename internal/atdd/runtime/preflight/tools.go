// tools.go holds the local-tool presence checks the preflight package
// invokes alongside its structural (repo / tier / sonar / board) checks.
// Lifted out of the driver so every "preflight" failure — missing
// directory, missing remote, missing CLI — surfaces through one
// aggregated error block at startup instead of in two separate phases
// (structural first, claude second).
package preflight

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// VerifyClaude runs `claude --no-update-check --version` as a cheap
// health check. Used by the implement-time preflight via Options.ClaudeCheck
// so missing-binary or missing-credentials failures surface at startup
// rather than several service-task spinners into the run.
//
// Returns nil on success; otherwise an error with operator guidance
// pointing at `claude /login` and the --manual-agents fallback.
func VerifyClaude(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "claude", "--no-update-check", "--version")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		tail := strings.TrimSpace(stderr.String())
		if tail == "" {
			tail = err.Error()
		}
		return fmt.Errorf(
			"claude CLI pre-flight failed: %s\n  Ensure `claude` is on PATH and authenticated via `claude /login` (credentials live in ~/.claude/).\n  Use --manual-agents to fall back to the v1 two-window workflow without the CLI.",
			tail)
	}
	return nil
}

// APIKeyEnvVar is the environment variable that makes `claude` bill the
// Anthropic API instead of the developer's Claude subscription login.
const APIKeyEnvVar = "ANTHROPIC_API_KEY"

// APIKeyBillingWarning returns the warning to show before the first agent
// dispatch when ANTHROPIC_API_KEY is set (each step's `claude` would then
// bill the API, silently), or "" when it is unset. getenv is os.Getenv in
// production; tests pass a fake. A warning, not a failure: billing the API
// can be deliberate.
func APIKeyBillingWarning(getenv func(string) string) string {
	if strings.TrimSpace(getenv(APIKeyEnvVar)) == "" {
		return ""
	}
	return APIKeyEnvVar + " is set: steps will bill the Anthropic API, not your subscription; unset it to use your plan"
}
