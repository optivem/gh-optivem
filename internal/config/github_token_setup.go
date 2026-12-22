// The token half of `environment setup`: for each GitHub token that is not set,
// rejected, lacks a scope or is about to expire, ask for a new one (hidden),
// check it with GitHub, and only then store it as a user environment variable.
//
// A token value is never printed, logged, put in an error or passed as a
// process argument.
package config

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"golang.org/x/term"
)

// githubTokenShape is a classic or fine-grained token. It also keeps anything
// that would need quoting out of the shell profile.
var githubTokenShape = regexp.MustCompile(`^(ghp_|github_pat_)[A-Za-z0-9_]+$`)

// tokenSetup carries the seams of the token step, so tests run it against
// fakes for GitHub, the prompt and the store.
type tokenSetup struct {
	client *http.Client
	// value is the token the environment holds now.
	value       func(name string) string
	interactive func() bool
	// readSecret reads one line without echoing it.
	readSecret func(prompt string) (string, error)
	// store persists the variable for new shells and says where.
	store func(name, value string) (where string, err error)
	// setenv makes the new value visible to the rest of this run.
	setenv func(name, value string) error
	say    func(format string, args ...any)
}

func newTokenSetup(say func(format string, args ...any)) tokenSetup {
	fd := int(os.Stdin.Fd())
	return tokenSetup{
		client:      &http.Client{Timeout: tokenAuthTimeout},
		value:       os.Getenv,
		interactive: func() bool { return term.IsTerminal(fd) },
		readSecret: func(prompt string) (string, error) {
			fmt.Fprint(os.Stderr, prompt)
			b, err := term.ReadPassword(fd)
			fmt.Fprintln(os.Stderr)
			return string(b), err
		},
		store:  newTokenStore().save,
		setenv: os.Setenv,
		say:    say,
	}
}

// run checks every GitHub token and renews those that need it. A token the
// user skips stays outstanding and is not an error; a new token that is
// rejected, or a state that cannot be determined, is.
func (t tokenSetup) run() error {
	var failures []error
	var saved []string
	var where string
	interactive := t.interactive()
	needsTerminal := false
	for _, spec := range githubTokenSpecs {
		name := spec.name
		st, err := checkGitHubToken(t.client, name, t.value(name))
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: could not check it: %w", name, err))
			continue
		}
		t.say("  %s: %s", name, st.describe())
		if st.state == tokenValid {
			continue
		}
		t.say("    Make a new token (classic), the scopes are ticked: %s", newTokenLink(name))
		if !interactive {
			needsTerminal = true
			continue
		}
		value, err := t.readSecret(fmt.Sprintf("    Paste the new %s, or press Enter to skip it: ", name))
		if err != nil {
			return errors.Join(append(failures, fmt.Errorf("%s: could not read the token: %w", name, err))...)
		}
		if value = strings.TrimSpace(value); value == "" {
			t.say("    %s skipped.", name)
			continue
		}
		if err := t.check(name, value); err != nil {
			failures = append(failures, fmt.Errorf("%s: the new token was not saved: %w", name, err))
			t.say("    %s: not saved.", name)
			continue
		}
		if where, err = t.store(name, value); err != nil {
			return errors.Join(append(failures, fmt.Errorf("%s: could not store it: %w", name, err))...)
		}
		if err := t.setenv(name, value); err != nil {
			return errors.Join(append(failures, fmt.Errorf("%s: stored, but not set for this run: %w", name, err))...)
		}
		t.say("    %s saved.", name)
		saved = append(saved, name)
	}
	if needsTerminal {
		t.say("  Standard input is not a terminal, so no token was asked for. Run `gh optivem environment setup` in a terminal (in mintty: `winpty gh optivem environment setup`).")
	}
	if len(saved) > 0 {
		t.say("  Saved %s to %s. Restart VS Code and your terminals so they see the new values.", strings.Join(saved, ", "), where)
	}
	return errors.Join(failures...)
}

// check accepts a new token only when GitHub reports it valid for name.
func (t tokenSetup) check(name, value string) error {
	if !githubTokenShape.MatchString(value) {
		return errors.New("it does not look like a GitHub token (it should start with ghp_ or github_pat_)")
	}
	st, err := checkGitHubToken(t.client, name, value)
	if err != nil {
		return err
	}
	if st.state != tokenValid {
		return errors.New(st.describe())
	}
	if name == "GHCR_TOKEN" {
		return ghcrTokenExchange(t.client, value, st.login)
	}
	return nil
}

// tokenStore persists a variable for new shells: in the user environment on
// Windows, in the shell profile elsewhere.
type tokenStore struct {
	goos, shell, zdotdir string
	homeDir              func() (string, error)
	// run executes a command with stdin and returns its combined output.
	run func(stdin, name string, args ...string) (string, error)
}

func newTokenStore() tokenStore {
	return tokenStore{
		goos:    runtime.GOOS,
		shell:   os.Getenv("SHELL"),
		zdotdir: os.Getenv("ZDOTDIR"),
		homeDir: os.UserHomeDir,
		run: func(stdin, name string, args ...string) (string, error) {
			cmd := exec.Command(name, args...)
			cmd.Stdin = strings.NewReader(stdin)
			out, err := cmd.CombinedOutput()
			return string(out), err
		},
	}
}

// save stores the variable and says where. value has passed githubTokenShape.
func (s tokenStore) save(name, value string) (string, error) {
	if s.goos == "windows" {
		// The value goes in on stdin, so it is never in the process's arguments
		// (which is why this is not setx).
		script := `$ErrorActionPreference='Stop'; ` +
			`[Environment]::SetEnvironmentVariable('` + name + `', [Console]::In.ReadLine(), 'User')`
		if out, err := s.run(value+"\n", powershellExe, powershellNoProfile, powershellCommand, script); err != nil {
			return "", fmt.Errorf("writing the user environment variable: %w\n%s", err, strings.TrimSpace(out))
		}
		return "your user environment", nil
	}
	path, err := s.profilePath()
	if err != nil {
		return "", err
	}
	return path, writeProfileExport(path, name, value)
}

// profilePath is the file new shells of the user's $SHELL read.
func (s tokenStore) profilePath() (string, error) {
	home, err := s.homeDir()
	if err != nil {
		return "", fmt.Errorf("finding your home directory: %w", err)
	}
	switch filepath.Base(s.shell) {
	case "zsh":
		if s.zdotdir != "" {
			return filepath.Join(s.zdotdir, ".zshrc"), nil
		}
		return filepath.Join(home, ".zshrc"), nil
	case "bash":
		// Terminals on macOS start login shells, which skip .bashrc.
		if s.goos == "darwin" {
			return filepath.Join(home, ".bash_profile"), nil
		}
		return filepath.Join(home, ".bashrc"), nil
	case "fish":
		return "", errors.New("fish does not read `export` lines: set it yourself with `set -Ux NAME <token>`")
	}
	return filepath.Join(home, ".profile"), nil
}

// writeProfileExport replaces the variable's export line in the profile, or
// appends one. The file is replaced in one rename, keeping its mode, so a
// failed write cannot leave a truncated profile.
func writeProfileExport(path, name, value string) error {
	// A symlinked profile (dotfiles repos) is written through, not replaced.
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("resolving %s: %w", path, err)
	}
	mode := os.FileMode(0o600)
	old, err := os.ReadFile(path)
	switch {
	case err == nil:
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("reading %s: %w", path, err)
		}
		mode = info.Mode().Perm()
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("reading %s: %w", path, err)
	}

	var b strings.Builder
	for _, line := range strings.SplitAfter(string(old), "\n") {
		if strings.HasPrefix(line, "export "+name+"=") {
			continue
		}
		b.WriteString(line)
	}
	if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "export %s=%s\n", name, value)

	tmp, err := os.CreateTemp(filepath.Dir(path), ".gh-optivem-*")
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	defer os.Remove(tmp.Name())
	_, werr := tmp.WriteString(b.String())
	if err := errors.Join(werr, tmp.Chmod(mode), tmp.Close()); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}
