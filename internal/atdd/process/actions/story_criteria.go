package actions

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/spec"
)

// Spec gate at the ATDD verify steps (optivem/gh-optivem#176, part of #167).
//
// verify-tests-fail and verify-tests-pass are shared by every flow, so the
// check is a no-op unless the suite is the acceptance suite AND the story's
// merged-criteria is non-empty. Otherwise it builds the spec report from the
// use cases and the JUnit results spec.yaml points at, and compares the state
// of each of the story's criteria with what the step expects:
//
//   - verify-tests-fail (check-story-criteria-not-passing): In progress or
//     Failing. The tests exist and are not passing yet. Planned (no test, or
//     only skipped results) and Verified (already passing) are mismatches.
//     Each criterion must also fail for the right reason
//     (optivem/gh-optivem#286): at least one of its tests fails, and every
//     failing test fails because the behaviour is missing (classifyRightRed),
//     not on a stub, a not-implemented exception, a compile error or a crash.
//   - verify-tests-pass (check-story-criteria-verified): Verified.
//
// A mismatch fails the step naming each criterion and its state or reason;
// the flow routes that failure to the test side's fix path. Deterministic — no
// agent.

// acceptanceSuite is the suite id of the whole acceptance run. Per-channel
// partitions (acceptance-<ch>) are not checked: their JUnit results cover one
// channel, so a criterion tested elsewhere would read as Planned.
const acceptanceSuite = "acceptance"

func (a actions) checkStoryCriteriaNotPassing(ctx *statemachine.Context) statemachine.Outcome {
	return a.checkStoryCriteria(ctx, "check-story-criteria-not-passing", "In progress or Failing (the tests exist and are not passing yet)", false, true,
		spec.StateInProgress, spec.StateFailing)
}

func (a actions) checkStoryCriteriaVerified(ctx *statemachine.Context) statemachine.Outcome {
	return a.checkStoryCriteria(ctx, "check-story-criteria-verified", "Verified", false, false, spec.StateVerified)
}

// checkStoryCriteriaVerifiedAll is the GREEN check of a channelled system. Its
// verify clones run per channel (suite acceptance-<ch>), where the check is
// skipped (one channel's results cover only that channel), so
// change-system-behavior runs this once after the last channel is green. It
// needs no suite param: the results glob reads every channel's report, so the
// criteria are judged on the whole acceptance suite.
func (a actions) checkStoryCriteriaVerifiedAll(ctx *statemachine.Context) statemachine.Outcome {
	return a.checkStoryCriteria(ctx, "check-story-criteria-verified-all", "Verified", true, false, spec.StateVerified)
}

// checkStoryCriteria compares each story criterion's state with allowed. With
// rightRed it also checks that each criterion whose state is allowed fails for
// the right reason (criteriaWrongRed).
func (a actions) checkStoryCriteria(ctx *statemachine.Context, action, want string, wholeSuite, rightRed bool, allowed ...spec.State) statemachine.Outcome {
	if !wholeSuite && strings.TrimSpace(ctx.Params["suite"]) != acceptanceSuite {
		return statemachine.Outcome{}
	}
	ids := mergedCriteriaIDs(ctx)
	if len(ids) == 0 {
		return statemachine.Outcome{}
	}
	rep, files, skip, err := a.storySpecReport()
	if skip != "" {
		fmt.Fprintf(a.deps.Out.Phase, "%s: skipped, %s.\n", action, skip)
		return statemachine.Outcome{}
	}
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", action, err)}
	}
	bad, good := criteriaNotIn(rep, ids, allowed)
	var problems []string
	if len(bad) > 0 {
		problems = append(problems, fmt.Sprintf("the story's criteria must be %s, but %s", want, strings.Join(bad, "; ")))
	}
	if rightRed && len(good) > 0 {
		wrong, err := criteriaWrongRed(files, good)
		if err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("%s: %w", action, err)}
		}
		if len(wrong) > 0 {
			problems = append(problems, "each new criterion must fail because the behaviour is missing (an assertion failure, a 404, an unknown UI element), but "+strings.Join(wrong, "; "))
		}
	}
	if len(problems) > 0 {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %s", action, strings.Join(problems, ". Also, "))}
	}
	fmt.Fprintf(a.deps.Out.Phase, "The story's criteria are %s (%s).\n", want, strings.Join(ids, ", "))
	return statemachine.Outcome{}
}

// mergedCriteriaIDs returns the merged criteria IDs from the context, trimmed,
// de-duplicated and in their original order.
func mergedCriteriaIDs(ctx *statemachine.Context) []string {
	var ids []string
	for id := range strings.SplitSeq(ctx.GetString(CtxKeyMergedCriteria), ",") {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// criteriaNotIn describes each criterion whose state in rep is not one of
// allowed, and returns the ids whose state is allowed as good. A criterion the
// report does not know is Planned.
func criteriaNotIn(rep spec.Report, ids []string, allowed []spec.State) (bad, good []string) {
	states := map[string]spec.State{}
	for _, uc := range rep.AllUseCases() {
		for _, c := range uc.Criteria {
			states[c.ID] = c.State
		}
	}
	for _, id := range ids {
		state, ok := states[id]
		if !ok {
			state = spec.StatePlanned
		}
		if slices.Contains(allowed, state) {
			good = append(good, id)
			continue
		}
		msg := fmt.Sprintf("%s is %s", id, state)
		if state == spec.StatePlanned {
			msg += " (no passing or failing test found)"
		}
		bad = append(bad, msg)
	}
	return bad, good
}

// criterionFailure is one failing test case linked to a criterion, with the
// failure detail its report carries (type, message, body).
type criterionFailure struct {
	test   string
	detail string
}

// criteriaWrongRed describes each criterion in ids that does not fail for the
// right reason: none of its tests fails, or a failing test's detail shows a
// broken test side (classifyRightRed). One line per criterion, naming the
// first wrong test.
func criteriaWrongRed(files []string, ids []string) ([]string, error) {
	failures, err := readCriterionFailures(files)
	if err != nil {
		return nil, err
	}
	var wrong []string
	for _, id := range ids {
		fails := failures[id]
		if len(fails) == 0 {
			wrong = append(wrong, id+" has no failing test")
			continue
		}
		for _, f := range fails {
			if ok, reason := classifyRightRed(f.detail); !ok {
				wrong = append(wrong, fmt.Sprintf("%s fails for the wrong reason in %s: %s", id, f.test, reason))
				break
			}
		}
	}
	return wrong, nil
}

type junitDetailSuite struct {
	Suites []junitDetailSuite `xml:"testsuite"`
	Cases  []junitDetailCase  `xml:"testcase"`
}

type junitDetailCase struct {
	Name       string        `xml:"name,attr"`
	Properties []xmlProperty `xml:"properties>property"`
	Problems   []junitDetail `xml:",any"`
}

type xmlProperty struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

type junitDetail struct {
	XMLName xml.Name
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Body    string `xml:",chardata"`
}

// readCriterionFailures reads the JUnit files the spec results point at (the
// runner's report, the same files the spec report is built from) and returns
// the failing test cases per criterion ID (a "tag" or "criterion" property
// UC-NNN.M, as spec.ReadJUnitFiles links them).
func readCriterionFailures(files []string) (map[string][]criterionFailure, error) {
	out := map[string][]criterionFailure{}
	var walk func(s junitDetailSuite)
	walk = func(s junitDetailSuite) {
		for _, c := range s.Cases {
			var details []string
			for _, p := range c.Problems {
				if n := p.XMLName.Local; n == "failure" || n == "error" {
					details = append(details, strings.TrimSpace(strings.Join([]string{p.Type, p.Message, strings.TrimSpace(p.Body)}, "\n")))
				}
			}
			if len(details) == 0 {
				continue
			}
			for _, id := range caseCriteria(c.Properties) {
				out[id] = append(out[id], criterionFailure{test: c.Name, detail: strings.Join(details, "\n")})
			}
		}
		for _, child := range s.Suites {
			walk(child)
		}
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("read JUnit XML %s: %w", f, err)
		}
		var root junitDetailSuite
		if err := xml.Unmarshal(data, &root); err != nil {
			return nil, fmt.Errorf("parse JUnit XML %s: %w", f, err)
		}
		walk(root)
	}
	return out, nil
}

// caseCriteria returns the criterion IDs a test case's properties carry.
func caseCriteria(props []xmlProperty) []string {
	var ids []string
	for _, p := range props {
		if p.Name != "tag" && p.Name != "criterion" {
			continue
		}
		if v := strings.TrimPrefix(strings.TrimSpace(p.Value), "@"); criterionIDPattern.MatchString(v) && !slices.Contains(ids, v) {
			ids = append(ids, v)
		}
	}
	return ids
}

var criterionIDPattern = regexp.MustCompile(`^UC-\d+\.\d+$`)

// storySpecReport builds the spec report from spec.yaml, the use cases and
// the JUnit results it points at, the same inputs as `gh optivem spec check`.
// The results path is derived from the system-test of the gh-optivem config
// the run was given (deps.Config: -c / GH_OPTIVEM_CONFIG), or of root's
// gh-optivem.yaml when no config is wired. spec.yaml is
// optional: when it is absent, or no results path can be derived, the check
// cannot run and skip carries the reason for the caller's notice. An
// unreadable or malformed spec.yaml, or a results glob that matches nothing,
// is an error.
//
// files are the JUnit files the report was built from.
func (a actions) storySpecReport() (rep spec.Report, files []string, skip string, err error) {
	root := a.deps.RepoPath
	if root == "" {
		root = "."
	}
	cfgFile := filepath.Join(root, specConfigFile)
	cfg, err := spec.LoadConfig(cfgFile)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return rep, nil, cfgFile + " not found (the spec gate is not configured)", nil
		}
		return rep, nil, "", err
	}
	results, rerr := a.specResults(cfg, root)
	if rerr != nil {
		if errors.Is(rerr, fs.ErrNotExist) || errors.Is(rerr, spec.ErrNoSystemTest) {
			return rep, nil, "no results path: " + rerr.Error() + " (the spec gate is not configured)", nil
		}
		return rep, nil, "", rerr
	}
	ucs, _, err := a.loadUseCases()
	if err != nil {
		return rep, nil, "", err
	}
	files, err = spec.ExpandResultGlobs(root, results, cfg.Exclude)
	if err != nil {
		return rep, nil, "", err
	}
	if len(files) == 0 {
		return rep, nil, "", fmt.Errorf("no JUnit XML files matched results %v (excluding %v) under %s; the acceptance run writes them", results, []string(cfg.Exclude), root)
	}
	tests, err := spec.ReadJUnitFiles(files)
	if err != nil {
		return rep, nil, "", err
	}
	return spec.BuildReport(ucs, tests, cfg, spec.Options{Mode: spec.ModeLenient, Now: time.Now()}), files, "", nil
}

// specResults returns the JUnit results globs for the spec gate. A spec.yaml
// that still sets the deprecated results key, or no wired config, resolves
// through root's gh-optivem.yaml (spec.Config.ResolveResults); otherwise the
// path comes from deps.Config's system-test, the config the run was given.
func (a actions) specResults(cfg spec.Config, root string) ([]string, error) {
	pc := a.deps.Config
	if pc == nil || len(cfg.Results) > 0 {
		return cfg.ResolveResults(root, os.Stderr)
	}
	if pc.SystemTest.Lang == "" {
		return nil, fmt.Errorf("the run's gh-optivem config: %w, so spec has no results path", spec.ErrNoSystemTest)
	}
	return spec.ResultsGlobs(pc.SystemTest.Lang, pc.SystemTest.Path)
}
