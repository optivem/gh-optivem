package main

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd"
	"github.com/optivem/gh-optivem/internal/atdd/disabledtests"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// pushSideRepo is a git repo holding the shop's monolith config
// (optivem/gh-optivem#397): commit writes files (empty content deletes) and
// commits them with msg, returning the new commit.
type pushSideRepo struct {
	t   *testing.T
	dir string
}

func newPushSideRepo(t *testing.T) (*pushSideRepo, string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "shop", "gh-optivem-monolith-java.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	initTestRepo(t, dir)
	r := &pushSideRepo{t: t, dir: dir}
	return r, r.commit("Add the config", map[string]string{"gh-optivem.yaml": string(data)})
}

func (r *pushSideRepo) commit(msg string, files map[string]string) string {
	r.t.Helper()
	for f, body := range files {
		p := filepath.Join(r.dir, filepath.FromSlash(f))
		if body == "" {
			mustGit(r.t, r.dir, "rm", "-q", f)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	mustGit(r.t, r.dir, "add", "--all")
	mustGit(r.t, r.dir, "commit", "-q", "-m", msg)
	return strings.TrimSpace(captureGitOut(r.t, r.dir, "rev-parse", "HEAD"))
}

const (
	pushAT  = "system-test/java/src/test/java/com/mycompany/myshop/systemtest/latest/acceptance/GiftWrapTest.java"
	pushSys = "system/monolith/java/src/main/java/Order.java"
)

func atSource(disabled string) string {
	ann := ""
	if disabled != "" {
		ann = "    @Disabled(\"" + disabled + "\")\n"
	}
	return "package acceptance;\n\nclass GiftWrapTest {\n    @Test\n" + ann + "    void shouldWrap() {\n        assertWrapped();\n    }\n}\n"
}

// A story's test-side push and its code-side push (optivem/gh-optivem#397):
// each stays on its side and is green; a code-side push that changes a test
// beyond its own disable annotations, or that adds a test, is red naming the
// file; a push naming no story is not checked; one naming several stories is
// red; a new branch is compared to the empty tree.
func TestPushCheckSide_ShopFixture(t *testing.T) {
	r, base := newPushSideRepo(t)
	cfg, err := projectconfig.Load(r.dir)
	if err != nil || cfg == nil {
		t.Fatalf("load config: %v", err)
	}
	useCase := path.Join(cfg.UseCasesPath(), "UC-001.md")
	disabled := atSource("#7")
	tests := r.commit("Gift wrap: acceptance tests (#7)", map[string]string{pushAT: disabled, useCase: "# UC-001\n"})
	enabled, _, err := disabledtests.Enable(disabledtests.Java, pushAT, []byte(disabled), "#7")
	if err != nil {
		t.Fatal(err)
	}
	code := r.commit("Gift wrap: system code (#7)", map[string]string{pushAT: string(enabled), pushSys: "class Order {}\n"})

	check := func(before, after string) (string, error) {
		var out bytes.Buffer
		err := runPushCheckSide(&out, r.dir, "", before, after)
		return out.String(), err
	}
	if out, err := check(base, tests); err != nil || !strings.Contains(out, "story #7's tests-side push") {
		t.Errorf("test-side push: out %q err %v, want green on the tests side", out, err)
	}
	if out, err := check(tests, code); err != nil || !strings.Contains(out, "story #7's code-side push") {
		t.Errorf("code-side push: out %q err %v, want green on the code side", out, err)
	}

	// A code-side push that changes the test beyond its annotation.
	mustGit(t, r.dir, "reset", "-q", "--hard", tests)
	edited := strings.Replace(string(enabled), "assertWrapped();", "// assertWrapped();", 1)
	bad := r.commit("Gift wrap: system code (#7)", map[string]string{pushAT: edited, pushSys: "class Order {}\n"})
	if _, err := check(tests, bad); err == nil || !strings.Contains(err.Error(), pushAT+":") || !strings.Contains(err.Error(), "beyond removing") {
		t.Errorf("edited test: err %v, want red naming %s", err, pushAT)
	}

	// A push mixing a new test with system code: the code side's rule fails it.
	mustGit(t, r.dir, "reset", "-q", "--hard", base)
	mixed := r.commit("Gift wrap (#7)", map[string]string{pushAT: disabled, pushSys: "class Order {}\n"})
	if _, err := check(base, mixed); err == nil || !strings.Contains(err.Error(), "a new test-side file") {
		t.Errorf("mixed push: err %v, want red on the new test", err)
	}

	// No story named (a bug fix: #9's tests were never disabled).
	mustGit(t, r.dir, "reset", "-q", "--hard", code)
	fix := r.commit("Fix the order total (#9)", map[string]string{pushAT: strings.Replace(string(enabled), "assertWrapped();", "assertWrapped(1);", 1), pushSys: "class Order { int total; }\n"})
	if out, err := check(code, fix); err != nil || !strings.Contains(out, "name no story") {
		t.Errorf("non-story push: out %q err %v, want green, nothing to check", out, err)
	}

	// Several stories in one push.
	mustGit(t, r.dir, "reset", "-q", "--hard", base)
	r.commit("Story 7 tests (#7)", map[string]string{pushAT: disabled})
	two := r.commit("Story 8 tests (#8)", map[string]string{strings.Replace(pushAT, "GiftWrap", "Discount", 1): strings.Replace(atSource("#8"), "GiftWrap", "Discount", 1)})
	if _, err := check(base, two); err == nil || !strings.Contains(err.Error(), "#7, #8") {
		t.Errorf("two stories: err %v, want red naming both", err)
	}

	// A new branch: compared to the empty tree.
	if out, err := check(atdd.ZeroSHA, base); err != nil || !strings.Contains(out, "name no story") {
		t.Errorf("new branch: out %q err %v, want green, nothing to check", out, err)
	}
	// A commit git does not know is an error, never a pass.
	if _, err := check("1234567890123456789012345678901234567890", base); err == nil {
		t.Error("an unknown before commit must be an error")
	}
	if _, err := check("", base); err == nil {
		t.Error("a missing before commit must be an error")
	}
}

// A repo with per-variant configs and no gh-optivem.yaml (shop,
// optivem/shop#525): the check reads the config --config names, and with none
// named it fails saying how to name one.
func TestPushCheckSide_ExplicitConfig(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "shop", "gh-optivem-monolith-java.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	initTestRepo(t, dir)
	r := &pushSideRepo{t: t, dir: dir}
	variant := "gh-optivem-monolith-java.yaml"
	base := r.commit("Add the variant config", map[string]string{variant: string(data)})
	tests := r.commit("Gift wrap: acceptance tests (#7)", map[string]string{pushAT: atSource("#7")})

	var out bytes.Buffer
	if err := runPushCheckSide(&out, dir, filepath.Join(dir, variant), base, tests); err != nil || !strings.Contains(out.String(), "story #7's tests-side push") {
		t.Errorf("explicit config: out %q err %v, want green on the tests side", out.String(), err)
	}
	if err := runPushCheckSide(&out, dir, "", base, tests); err == nil || !strings.Contains(err.Error(), "--config") {
		t.Errorf("no config: err %v, want an error naming --config", err)
	}
	if err := runPushCheckSide(&out, dir, filepath.Join(dir, "missing.yaml"), base, tests); err == nil {
		t.Error("a named config that does not exist must be an error")
	}
}
