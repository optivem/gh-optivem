// The token half of `environment setup`: for each GitHub token that is not set,
// rejected, lacks a scope or is about to expire, say how to renew it, ask for
// the value (hidden), check it with GitHub, and only then store it as a user
// environment variable. For a rejected one the current value is asked first:
// this computer may only hold an old one.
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
	"slices"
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
	// current is the saved token, and what to say when it is not simply the one
	// this terminal holds.
	current     func(name string) (value, note string, err error)
	interactive func() bool
	// readSecret reads one line without echoing it.
	readSecret func(prompt string) (string, error)
	// canStore fails when the user's shell is one the store cannot write for.
	canStore func() error
	// store persists the variable for new shells and says where; note, when
	// not empty, is something else it changed.
	store func(name, value string) (where, note string, err error)
	// setenv makes the new value visible to the rest of this run.
	setenv func(name, value string) error
	say    func(format string, args ...any)
}

func newTokenSetup(say func(format string, args ...any)) tokenSetup {
	fd := int(os.Stdin.Fd())
	store := newTokenStore()
	return tokenSetup{
		client:      &http.Client{Timeout: tokenAuthTimeout},
		current:     store.current,
		interactive: func() bool { return term.IsTerminal(fd) },
		readSecret: func(prompt string) (string, error) {
			fmt.Fprint(os.Stderr, prompt)
			b, err := term.ReadPassword(fd)
			fmt.Fprintln(os.Stderr)
			return string(b), err
		},
		canStore: store.supported,
		store:    store.save,
		setenv:   os.Setenv,
		say:      say,
	}
}

// staleNote says that the saved value of name is used, not the terminal's;
// terminalNote that there is no saved one, so the terminal's is used.
const (
	staleNote    = "%s: this terminal has another copy than the saved value; the saved one is used. Restart VS Code and your terminals."
	terminalNote = "%s is not saved in your user environment; using this terminal's copy."
)

// useSavedTokens puts the saved value of each GitHub token into this run's
// environment, so `verify` checks, and `init` uses, what new terminals get.
func useSavedTokens(s tokenStore, setenv func(name, value string) error, warn func(string)) error {
	for _, spec := range githubTokenSpecs {
		if err := useSavedToken(s, spec.name, setenv, warn); err != nil {
			return err
		}
	}
	return nil
}

func useSavedToken(s tokenStore, name string, setenv func(name, value string) error, warn func(string)) error {
	value, note, err := s.current(name)
	if err != nil {
		return err
	}
	if note == "" {
		return nil
	}
	warn(note)
	if err := setenv(name, value); err != nil {
		return fmt.Errorf("%s: using the saved value: %w", name, err)
	}
	return nil
}

// isGitHubToken says whether name is one of the tokens a tokenStore saves.
func isGitHubToken(name string) bool {
	return slices.ContainsFunc(githubTokenSpecs, func(s githubTokenSpec) bool { return s.name == name })
}

// current returns the value new terminals get. On Windows that is the user
// environment variable, which is newer than this terminal's copy after a
// change; without one, and elsewhere, it is this process's environment (a CI
// runner, a machine variable, the .env file). note announces a saved value
// that differs from this process's, and the fallback on Windows.
func (s tokenStore) current(name string) (value, note string, err error) {
	env := s.getenv(name)
	if s.goos != "windows" {
		return env, "", nil
	}
	script := `$ErrorActionPreference='Stop'; [Console]::Out.Write([Environment]::GetEnvironmentVariable('` + name + `', 'User'))`
	out, err := s.read(powershellExe, powershellNoProfile, powershellCommand, script)
	if err != nil {
		return "", "", fmt.Errorf("reading %s from your user environment: %w", name, err)
	}
	switch saved := strings.TrimSpace(out); {
	case saved == "" && env != "":
		return env, fmt.Sprintf(terminalNote, name), nil
	case saved == "":
		return "", "", nil
	case saved != env:
		return saved, fmt.Sprintf(staleNote, name), nil
	default:
		return saved, "", nil
	}
}

// run checks every GitHub token and renews those that need it. A token the
// user skips stays outstanding and is not an error; a new token that is
// rejected, or a state that cannot be determined, is.
func (t tokenSetup) run() error {
	var failures []error
	var saved []string
	var stop bool
	var where string
	interactive := t.interactive()
	needsTerminal := false
	unsupported := t.canStore()
	var byHand []string
	for _, spec := range githubTokenSpecs {
		name := spec.name
		current, note, err := t.current(name)
		if err != nil {
			failures = append(failures, err)
			break
		}
		if note != "" {
			t.say("  %s", note)
			if err := t.setenv(name, current); err != nil {
				failures = append(failures, fmt.Errorf("%s: using the saved value: %w", name, err))
				break
			}
		}
		st, err := checkGitHubToken(t.client, name, current)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: could not check it: %w", name, err))
			continue
		}
		state := st.describe()
		renew := st.state != tokenValid
		// GitHub's answer is not enough for GHCR_TOKEN: verify also runs the
		// ghcr.io exchange, so setup offers to renew one that only fails there.
		if name == "GHCR_TOKEN" && !renew {
			err := ghcrTokenExchange(t.client, current, st.login)
			var refused ghcrTokenRefused
			switch {
			case errors.As(err, &refused):
				state, renew = "refused by the ghcr.io token exchange", true
			case err != nil:
				failures = append(failures, fmt.Errorf("%s: could not check it: %w", name, err))
				continue
			}
		}
		t.say("  %s: %s", name, state)
		if !renew {
			continue
		}
		advise := func(st githubTokenStatus) {
			for _, line := range renewAdvice(name, st) {
				t.say("    %s", line)
			}
		}
		if st.state == tokenRejected {
			t.say("    %s", rejectedNote)
		}
		if unsupported != nil {
			advise(st)
			byHand = append(byHand, name)
			continue
		}
		if !interactive {
			advise(st)
			needsTerminal = true
			continue
		}
		// save stores a checked value; stop is set when nothing more can be saved.
		save := func(value, warning string) {
			at, note, err := t.store(name, value)
			if err != nil {
				failures = append(failures, fmt.Errorf("%s: could not store it: %w", name, err))
				stop = true
				return
			}
			where = at
			if warning != "" {
				t.say("    Warning: %s", warning)
			}
			t.say("    %s saved.", name)
			if note != "" {
				t.say("    %s", note)
			}
			saved = append(saved, name)
			if err := t.setenv(name, value); err != nil {
				failures = append(failures, fmt.Errorf("%s: stored, but not set for this run: %w", name, err))
				stop = true
			}
		}
		ask := func(prompt string) (string, bool) {
			value, err := t.readSecret(prompt)
			if err != nil {
				failures = append(failures, fmt.Errorf("%s: could not read the token: %w", name, err))
				stop = true
				return "", false
			}
			return strings.TrimSpace(value), true
		}

		if st.state == tokenRejected {
			value, ok := ask(fmt.Sprintf("    If you have the current value of %s (another computer, password manager), paste it, or press Enter: ", name))
			if !ok {
				break
			}
			if value != "" {
				got, warning, err := t.check(name, value)
				if err == nil {
					save(value, warning)
					if stop {
						break
					}
					continue
				}
				// Without an answer about the value it may be good, and
				// regenerating would revoke it everywhere.
				if !refusesValue(value, got, err) {
					failures = append(failures, fmt.Errorf("%s: could not check the current value: %w", name, err))
					t.say("    %s: the value could not be checked, so it was not saved. Run this again later.", name)
					continue
				}
				t.say("    That value is not saved: %v.", err)
				if got.state == tokenMissingScope {
					st = got
				}
			}
		}
		advise(st)
		value, ok := ask(fmt.Sprintf("    Paste the new %s, or press Enter to skip it: ", name))
		if !ok {
			break
		}
		if value == "" {
			t.say("    %s skipped.", name)
			continue
		}
		_, warning, err := t.check(name, value)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: the new token was not saved: %w", name, err))
			t.say("    %s: not saved.", name)
			continue
		}
		save(value, warning)
		if stop {
			break
		}
	}
	if len(byHand) > 0 {
		t.say("  No token was asked for, because it could not be saved: %v.", unsupported)
		t.say("  Set %s by hand with the advice above, then restart your terminals.", strings.Join(byHand, ", "))
	}
	if needsTerminal {
		t.say("  Standard input is not a terminal, so no token was asked for. Run `gh optivem environment setup` in a terminal (in mintty: `winpty gh optivem environment setup`).")
	}
	if len(saved) > 0 {
		t.say("  Saved %s to %s. Restart VS Code and your terminals so they see the new values.", strings.Join(saved, ", "), where)
	}
	return errors.Join(failures...)
}

// check accepts a value GitHub reports valid for name. One that expires soon
// is accepted with a warning. The status is what GitHub said, when it did.
func (t tokenSetup) check(name, value string) (st githubTokenStatus, warning string, err error) {
	if !githubTokenShape.MatchString(value) {
		return st, "", errors.New("it does not look like a GitHub token (it should start with ghp_ or github_pat_)")
	}
	st, err = checkGitHubToken(t.client, name, value)
	if err != nil {
		return st, "", err
	}
	switch st.state {
	case tokenValid:
	case tokenExpiring:
		warning = fmt.Sprintf("%s %s.", name, st.describe())
	default:
		return st, "", errors.New(st.describe())
	}
	if name == "GHCR_TOKEN" {
		return st, warning, ghcrTokenExchange(t.client, value, st.login)
	}
	return st, warning, nil
}

// refusesValue tells whether check's error is an answer about the value (wrong
// shape, 401, missing scope, refused by ghcr.io), not a failure to get one.
func refusesValue(value string, st githubTokenStatus, err error) bool {
	var refused ghcrTokenRefused
	return !githubTokenShape.MatchString(value) || st.state == tokenRejected ||
		st.state == tokenMissingScope || errors.As(err, &refused)
}

// tokenStore persists a variable for new shells: in the user environment on
// Windows, in the shell profile elsewhere.
type tokenStore struct {
	goos, shell, zdotdir string
	homeDir              func() (string, error)
	getenv               func(string) string
	// read executes a command and returns its standard output only; a failure
	// carries what it wrote to standard error.
	read func(name string, args ...string) (string, error)
	// run executes a command with stdin and returns its combined output.
	run func(stdin, name string, args ...string) (string, error)
}

func newTokenStore() tokenStore {
	return tokenStore{
		goos:    runtime.GOOS,
		shell:   os.Getenv("SHELL"),
		zdotdir: os.Getenv("ZDOTDIR"),
		homeDir: os.UserHomeDir,
		getenv:  os.Getenv,
		read: func(name string, args ...string) (string, error) {
			out, err := exec.Command(name, args...).Output()
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
			}
			return string(out), err
		},
		run: func(stdin, name string, args ...string) (string, error) {
			cmd := exec.Command(name, args...)
			cmd.Stdin = strings.NewReader(stdin)
			out, err := cmd.CombinedOutput()
			return string(out), err
		},
	}
}

// supported fails, before any token is asked for, when new shells would not
// read what save writes; the error says how to set a variable by hand.
func (s tokenStore) supported() error {
	if s.goos == "windows" {
		return nil
	}
	if s.shell == "" {
		return errors.New("SHELL is not set, so your shell is unknown: add `export NAME=<token>` (or its equivalent) to the file your shell reads at startup")
	}
	shell := filepath.Base(s.shell)
	switch shell {
	case "zsh", "bash", "sh", "dash", "ksh":
		return nil
	}
	byHand := "set NAME in the file it reads at startup"
	switch shell {
	case "fish":
		byHand = "run `set -Ux NAME <token>`"
	case "csh", "tcsh":
		byHand = "add `setenv NAME <token>` to ~/.cshrc or ~/.tcshrc"
	case "nu":
		byHand = "add `$env.NAME = \"<token>\"` to config.nu"
	case "pwsh":
		byHand = "add `$env:NAME = '<token>'` to your $PROFILE"
	}
	return fmt.Errorf("the shell %s is not supported: %s", shell, byHand)
}

// save stores the variable and says where. value has passed githubTokenShape.
func (s tokenStore) save(name, value string) (where, note string, err error) {
	if s.goos == "windows" {
		// The value goes in on stdin, so it is never in the process's arguments
		// (which is why this is not setx).
		script := `$ErrorActionPreference='Stop'; ` +
			`[Environment]::SetEnvironmentVariable('` + name + `', [Console]::In.ReadLine(), 'User')`
		if out, err := s.run(value+"\n", powershellExe, powershellNoProfile, powershellCommand, script); err != nil {
			return "", "", fmt.Errorf("writing the user environment variable: %w\n%s", err, strings.TrimSpace(out))
		}
		return "your user environment", "", nil
	}
	if err := s.supported(); err != nil {
		return "", "", err
	}
	path, err := s.profilePath()
	if err != nil {
		return "", "", err
	}
	tightened, err := writeProfileExport(path, name, value)
	if err != nil {
		return "", "", err
	}
	if tightened {
		note = "The permissions of " + path + " were tightened so that only you can read it."
	}
	return path, note, nil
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
			return bashLoginProfile(home)
		}
		return filepath.Join(home, ".bashrc"), nil
	}
	return filepath.Join(home, ".profile"), nil
}

// bashLoginProfile is the one file a bash login shell reads: the first of
// .bash_profile, .bash_login and .profile that exists. Creating .bash_profile
// beside one of the others would stop bash reading it.
func bashLoginProfile(home string) (string, error) {
	for _, file := range []string{".bash_profile", ".bash_login", ".profile"} {
		path := filepath.Join(home, file)
		_, err := os.Stat(path)
		if err == nil {
			return path, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("reading %s: %w", path, err)
		}
	}
	return filepath.Join(home, ".bash_profile"), nil
}

// onlyExport matches a line that does nothing but export name, so replacing it
// loses no other setting.
func onlyExport(name string) *regexp.Regexp {
	return regexp.MustCompile(`^[ \t]*export[ \t]+` + regexp.QuoteMeta(name) +
		`=("[^"$\x60\\]*"|'[^']*'|[A-Za-z0-9_./-]*)([ \t]+#.*)?[ \t]*\r?\n?$`)
}

// continues reports whether the line runs on into the next one.
func continues(line string) bool {
	return strings.HasSuffix(strings.TrimRight(line, "\r\n"), `\`)
}

// writeProfileExport replaces the variable's export line in the profile, or
// appends one; a line that also sets something else is left, and the appended
// export wins over it. The profile now holds a token, so group and others lose
// their access (tightened reports that they had some). The file is replaced in
// one rename, so a failed write cannot leave a truncated profile.
func writeProfileExport(path, name, value string) (tightened bool, err error) {
	// A symlinked profile (dotfiles repos) is written through, not replaced.
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("resolving %s: %w", path, err)
	}
	mode := os.FileMode(0o600)
	old, err := os.ReadFile(path)
	switch {
	case err == nil:
		info, err := os.Stat(path)
		if err != nil {
			return false, fmt.Errorf("reading %s: %w", path, err)
		}
		mode = info.Mode().Perm() & 0o700
		tightened = info.Mode().Perm() != mode
	case !errors.Is(err, os.ErrNotExist):
		return false, fmt.Errorf("reading %s: %w", path, err)
	}

	var b strings.Builder
	exportLine := onlyExport(name)
	continued := false
	for _, line := range strings.SplitAfter(string(old), "\n") {
		drop := !continued && exportLine.MatchString(line)
		continued = continues(line)
		if !drop {
			b.WriteString(line)
		}
	}
	if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
		b.WriteString("\n")
	}
	// A dangling backslash on the last line would swallow the new export.
	if continues(b.String()) {
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "export %s=%s\n", name, value)

	tmp, err := os.CreateTemp(filepath.Dir(path), ".gh-optivem-*")
	if err != nil {
		return false, fmt.Errorf("writing %s: %w", path, err)
	}
	defer os.Remove(tmp.Name())
	_, werr := tmp.WriteString(b.String())
	if err := errors.Join(werr, tmp.Chmod(mode), tmp.Close()); err != nil {
		return false, fmt.Errorf("writing %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return false, fmt.Errorf("writing %s: %w", path, err)
	}
	return tightened, nil
}
