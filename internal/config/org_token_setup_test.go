package config

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

const (
	verifyValue = "ghp_verifySECRET"
	// fineGrained is valid, but GitHub does not report its scopes.
	fineGrained = "github_pat_fineSECRET"
)

// fakeOrgSetup answers gh from a table of organization secrets and records
// each secret written; GitHub, the prompt and the local store are the fakes of
// fakeTokenSetup.
type fakeOrgSetup struct {
	*fakeTokenSetup
	org orgTokenSetup
	// secrets is what the organization has: "<name>\t<visibility>" lines.
	secrets string
	// repos are the selected repositories of each secret, one per line.
	repos  string
	ghErr  map[string]error // by the first two gh arguments
	calls  [][]string
	stdins map[string]string // by secret name
}

func newFakeOrgSetup(t *testing.T, answers ...string) *fakeOrgSetup {
	t.Helper()
	f := &fakeOrgSetup{fakeTokenSetup: newFakeTokenSetup(t, nil, answers...), ghErr: map[string]error{}, stdins: map[string]string{}}
	f.client = newTestClient(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Host == "ghcr.io" {
			_, _ = io.WriteString(w, `{"token":"jwt"}`)
			return
		}
		switch req.Header.Get("Authorization") {
		case "Bearer " + goodToken:
			w.Header().Set("X-OAuth-Scopes", "write:packages, delete:packages")
		case "Bearer " + verifyValue:
			w.Header().Set("X-OAuth-Scopes", "repo, workflow, delete_repo")
		case "Bearer " + fineGrained:
		default:
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"login":"test-user"}`)
	})
	f.org = orgTokenSetup{org: "acme", tokenSetup: f.tokenSetup, gh: func(stdin string, args ...string) (string, error) {
		f.calls = append(f.calls, args)
		if err := f.ghErr[strings.Join(args[:2], " ")]; err != nil {
			return "", err
		}
		switch {
		case args[0] == "secret":
			f.stdins[args[2]] = stdin
			return "", nil
		case strings.Contains(strings.Join(args, " "), "/repositories"):
			return f.repos, nil
		}
		return f.secrets, nil
	}}
	return f
}

// setCall returns the arguments of the gh call that wrote the named secret.
func (f *fakeOrgSetup) setCall(t *testing.T, name string) string {
	t.Helper()
	for _, c := range f.calls {
		if c[0] == "secret" && c[2] == name {
			return strings.Join(c, " ")
		}
	}
	t.Fatalf("%s was not written; gh calls: %v", name, f.calls)
	return ""
}

// assertNothingSaved fails when a secret or a local copy was written.
func (f *fakeOrgSetup) assertNothingSaved(t *testing.T) {
	t.Helper()
	if len(f.stdins) != 0 || len(f.stored) != 0 {
		t.Errorf("saved %d organization secret(s) and %d local token(s), want none", len(f.stdins), len(f.stored))
	}
}

func TestOrgTokenSetup_SavesEachTokenPastedOnce(t *testing.T) {
	f := newFakeOrgSetup(t, " "+goodToken+" ", verifyValue)
	err := f.org.run()
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if f.stdins["GHCR_TOKEN"] != goodToken || f.stdins["VERIFY_TOKEN"] != verifyValue || len(f.stdins) != 2 {
		t.Errorf("wrote %d secret(s), want GHCR_TOKEN and VERIFY_TOKEN on standard input", len(f.stdins))
	}
	if len(f.stored) != 1 || f.stored["GHCR_TOKEN"] != goodToken {
		t.Errorf("stored %d token(s) on this computer, want only GHCR_TOKEN", len(f.stored))
	}
	if f.prompts != 2 {
		t.Errorf("prompts = %d, want 2", f.prompts)
	}
	for _, name := range []string{"GHCR_TOKEN", "VERIFY_TOKEN"} {
		if got, want := f.setCall(t, name), "secret set "+name+" --org acme --visibility all"; got != want {
			t.Errorf("new secret written with %q, want %q", got, want)
		}
	}
	for _, c := range f.calls {
		if strings.Contains(strings.Join(c, " "), "SECRET") {
			t.Error("a token value is in gh's arguments")
		}
	}
	f.assertNoSecret(t, err)
}

func TestOrgTokenSetup_KeepsTheVisibility(t *testing.T) {
	cases := map[string]struct{ visibility, repos, want string }{
		"all":              {"all", "", "--visibility all"},
		"private":          {"private", "", "--visibility private"},
		"selected":         {"selected", "shop\ngreeter\n", "--visibility selected --repos shop,greeter"},
		"selected, no one": {"selected", "", "--visibility selected --no-repos-selected"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeOrgSetup(t, "", verifyValue)
			f.secrets, f.repos = "OTHER\tprivate\nVERIFY_TOKEN\t"+tc.visibility+"\n", tc.repos
			if err := f.org.run(); err != nil {
				t.Fatalf("run: %v", err)
			}
			if got, want := f.setCall(t, "VERIFY_TOKEN"), "secret set VERIFY_TOKEN --org acme "+tc.want; got != want {
				t.Errorf("wrote with %q, want %q", got, want)
			}
			if len(f.stdins) != 1 {
				t.Errorf("wrote %d secrets, want only the one not skipped", len(f.stdins))
			}
		})
	}
}

func TestOrgTokenSetup_UnknownVisibilityStopsBeforeAsking(t *testing.T) {
	f := newFakeOrgSetup(t)
	f.secrets = "GHCR_TOKEN\tsomething\n"
	if err := f.org.run(); err == nil || !strings.Contains(err.Error(), "something") {
		t.Fatalf("error = %v, want the unknown visibility named", err)
	}
	f.assertNothingSaved(t)
}

func TestOrgTokenSetup_OneBadTokenSavesNothing(t *testing.T) {
	cases := map[string]struct {
		answers []string
		want    string
	}{
		"rejected second": {[]string{goodToken, badToken}, "VERIFY_TOKEN: expired or revoked"},
		"missing scope":   {[]string{goodToken, goodToken}, "VERIFY_TOKEN: missing the scope(s) repo, workflow, delete_repo"},
		"not a token":     {[]string{goodToken, "pasted SECRET"}, "VERIFY_TOKEN: it does not look like a GitHub token"},
		"both named":      {[]string{badToken, badToken}, "GHCR_TOKEN: expired or revoked (GitHub says 401)\nVERIFY_TOKEN: expired"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeOrgSetup(t, tc.answers...)
			err := f.org.run()
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "nothing was saved") {
				t.Errorf("error = %v, want %q and that nothing was saved", err, tc.want)
			}
			f.assertNothingSaved(t)
			f.assertNoSecret(t, err)
		})
	}
}

func TestOrgTokenSetup_RefusesATokenWhoseScopesAreNotReported(t *testing.T) {
	for name, answers := range map[string][]string{
		"GHCR_TOKEN":   {fineGrained, verifyValue},
		"VERIFY_TOKEN": {goodToken, fineGrained},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeOrgSetup(t, answers...)
			err := f.org.run()
			for _, want := range []string{"nothing was saved", name + ": its scopes can't be checked", "classic token", newTokenLink(name)} {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("error = %v, want %q", err, want)
				}
			}
			f.assertNothingSaved(t)
			f.assertNoSecret(t, err)
		})
	}
}

// Without --org a fine-grained token is still accepted.
func TestTokenSetup_AcceptsATokenWhoseScopesAreNotReported(t *testing.T) {
	f := newFakeOrgSetup(t)
	if _, _, err := f.tokenSetup.check("GHCR_TOKEN", fineGrained); err != nil {
		t.Errorf("check: %v", err)
	}
}

func TestOrgTokenSetup_StopsBeforeAsking(t *testing.T) {
	cases := map[string]struct {
		arrange func(*fakeOrgSetup)
		want    []string
	}{
		"missing permission": {func(f *fakeOrgSetup) {
			f.ghErr["api --paginate"] = errors.New("gh: Must have admin rights (HTTP 403)")
		}, []string{"acme", "Must have admin rights", "gh auth refresh -h github.com -s admin:org"}},
		"unknown organization": {func(f *fakeOrgSetup) {
			f.ghErr["api --paginate"] = errors.New("gh: Not Found (HTTP 404)")
		}, []string{"no organization with that name", "gh auth refresh -h github.com -s admin:org"}},
		"GitHub does not answer": {func(f *fakeOrgSetup) {
			f.ghErr["api --paginate"] = errors.New("gh: Bad Gateway (HTTP 502)")
		}, []string{"HTTP 502", "could not read"}},
		"no terminal": {func(f *fakeOrgSetup) {
			f.org.interactive = func() bool { return false }
		}, []string{"not a terminal", "--org acme"}},
		"no local store": {func(f *fakeOrgSetup) {
			f.org.canStore = func() error { return errors.New("the shell fish is not supported") }
		}, []string{"fish"}},
		"bad name": {func(f *fakeOrgSetup) {
			f.org.org = "acme/repos"
		}, []string{"acme/repos", "not an organization name"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeOrgSetup(t, goodToken, verifyValue)
			tc.arrange(f)
			err := f.org.run()
			for _, want := range tc.want {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("error = %v, want %q", err, want)
				}
			}
			if f.prompts != 0 {
				t.Errorf("asked for %d token(s), want none", f.prompts)
			}
			f.assertNothingSaved(t)
		})
	}
}

func TestOrgTokenSetup_AFailedWriteNamesWhatIsNotSaved(t *testing.T) {
	f := newFakeOrgSetup(t, goodToken, verifyValue)
	f.ghErr["secret set"] = errors.New("refused " + goodToken)
	err := f.org.run()
	if err == nil || !strings.Contains(err.Error(), "not saved: GHCR_TOKEN, VERIFY_TOKEN") {
		t.Errorf("error = %v, want both tokens named as not saved", err)
	}
	f.assertNothingSaved(t)
	f.assertNoSecret(t, err)
}

func TestOrgTokenSetup_AFailedLocalSaveSaysTheSecretIsUpdated(t *testing.T) {
	f := newFakeOrgSetup(t, goodToken, verifyValue)
	f.org.store = func(string, string) (string, string, error) { return "", "", errors.New("disk full") }
	err := f.org.run()
	if err == nil || !strings.Contains(err.Error(), "GHCR_TOKEN: the acme secret is updated, but") || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("error = %v, want the secret as updated and the local save as failed", err)
	}
	if len(f.stdins) != 2 {
		t.Errorf("wrote %d secrets, want both", len(f.stdins))
	}
}

// Only pipelines use VERIFY_TOKEN, so the commands that check this computer
// must not ask for it.
func TestVerifyTokenIsNotALocalToken(t *testing.T) {
	if isGitHubToken("VERIFY_TOKEN") {
		t.Error("VERIFY_TOKEN is among the tokens this computer needs")
	}
	if got := githubTokenScopes("VERIFY_TOKEN"); !slices.Equal(got, []string{"repo", "workflow", "delete_repo"}) {
		t.Errorf("VERIFY_TOKEN scopes = %v", got)
	}
}
