package agents

import (
	"strings"
	"testing"
)

func TestSplitFrontmatter(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		wantFM  string
		wantOut string
	}{
		{
			name:    "no frontmatter",
			in:      "You are an agent.\n",
			wantFM:  "",
			wantOut: "You are an agent.\n",
		},
		{
			name:    "well-formed",
			in:      "---\nmodel: sonnet\neffort: medium\n---\nYou are an agent.\n",
			wantFM:  "model: sonnet\neffort: medium\n",
			wantOut: "You are an agent.\n",
		},
		{
			name:    "frontmatter with comments",
			in:      "---\n# tuning notes\nmodel: haiku\n---\nbody",
			wantFM:  "# tuning notes\nmodel: haiku\n",
			wantOut: "body",
		},
		{
			name: "CRLF line endings",
			// Windows operators may save the file with CRLF — splitter must cope.
			in:      "---\r\nmodel: sonnet\r\n---\r\nBody line.\r\n",
			wantFM:  "model: sonnet\r\n",
			wantOut: "Body line.\r\n",
		},
		{
			name: "missing closing marker",
			// Without a closing `---`, treat the whole file as body so the
			// agent prompt still loads (degraded → no tuning) instead of
			// silently swallowing content.
			in:      "---\nmodel: sonnet\nYou are an agent.\n",
			wantFM:  "",
			wantOut: "---\nmodel: sonnet\nYou are an agent.\n",
		},
		{
			name:    "leading whitespace before opening marker",
			in:      "  ---\nmodel: sonnet\n---\nbody",
			wantFM:  "",
			wantOut: "  ---\nmodel: sonnet\n---\nbody",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotFM, gotOut := splitFrontmatter(tt.in)
			if gotFM != tt.wantFM {
				t.Errorf("frontmatter:\n got: %q\nwant: %q", gotFM, tt.wantFM)
			}
			if gotOut != tt.wantOut {
				t.Errorf("body:\n got: %q\nwant: %q", gotOut, tt.wantOut)
			}
		})
	}
}

func TestLoadTuning_AcceptanceTestWriter(t *testing.T) {
	// Pins the acceptance-test-writer frontmatter so a careless edit
	// doesn't silently drop the per-agent tuning back to session
	// defaults (Opus + max effort) — which would re-introduce the cost
	// spike the frontmatter was added to fix.
	got, err := DefaultAgentSet().LoadTuning("acceptance-test-writer")
	if err != nil {
		t.Fatalf("LoadTuning: %v", err)
	}
	if got.Model != "sonnet" {
		t.Errorf("Model = %q, want %q", got.Model, "sonnet")
	}
	if got.Effort != "medium" {
		t.Errorf("Effort = %q, want %q", got.Effort, "medium")
	}
}

func TestLoadTuning_EveryAgentDeclaresTuning(t *testing.T) {
	// Mandatory-frontmatter contract: every embedded agent must declare
	// model + effort. A new agent added without frontmatter would
	// silently inherit the operator's session default (typically Opus +
	// max) — this test catches that at build time instead of at the
	// first surprising bill.
	for _, name := range DefaultAgentSet().Names() {
		t.Run(name, func(t *testing.T) {
			tuning, err := DefaultAgentSet().LoadTuning(name)
			if err != nil {
				t.Fatalf("LoadTuning(%q): %v", name, err)
			}
			if tuning.Model == "" {
				t.Errorf("Model is empty")
			}
			if tuning.Effort == "" {
				t.Errorf("Effort is empty")
			}
		})
	}
}

func TestParseTuningFrontmatter_Rejections(t *testing.T) {
	// Validator regression coverage — keeps the contract decoupled from
	// which embedded agents happen to exist today.
	tests := []struct {
		name    string
		fm      string
		wantSub string
	}{
		{"empty", "", "no frontmatter"},
		{"missing both", "# only a comment\n", "missing required `model:`"},
		{"missing effort", "model: sonnet\n", "missing required `effort:`"},
		{"missing model", "effort: medium\n", "missing required `model:`"},
		{"malformed yaml", "model: : :\n", "parse frontmatter"},
		{"empty tools entry", "model: sonnet\neffort: medium\ntools: [Read, \"\"]\n", "is empty"},
		{"comma in tools entry", "model: sonnet\neffort: medium\ntools: [\"Read,Edit\"]\n", "must not contain a comma"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseTuningFrontmatter(tt.fm)
			if err == nil {
				t.Fatalf("got nil error, want substring %q", tt.wantSub)
			}
			if !strings.Contains(err.Error(), tt.wantSub) {
				t.Errorf("got err %q, want substring %q", err.Error(), tt.wantSub)
			}
		})
	}
}

func TestParseTuningFrontmatter_Accepts(t *testing.T) {
	got, err := parseTuningFrontmatter("model: sonnet\neffort: medium\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got.Model != "sonnet" || got.Effort != "medium" {
		t.Errorf("got %+v, want {sonnet medium}", got)
	}
}

func TestParseTuningFrontmatter_Tools(t *testing.T) {
	got, err := parseTuningFrontmatter("model: sonnet\neffort: medium\ntools: [Read, Glob, \"Bash(gh optivem *)\"]\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	want := []string{"Read", "Glob", "Bash(gh optivem *)"}
	if strings.Join(got.Tools, "|") != strings.Join(want, "|") {
		t.Errorf("Tools: got %q, want %q", got.Tools, want)
	}

	noTools, err := parseTuningFrontmatter("model: sonnet\neffort: medium\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if noTools.Tools != nil {
		t.Errorf("Tools: got %q, want nil when `tools:` absent", noTools.Tools)
	}
}

func TestFixKindAgentsExist(t *testing.T) {
	// Pins the closed set of failure-kinds the YAML's
	// `agent: "${failure-kind}-fixer"` template (process-flow.yaml,
	// `fix` MID) resolves against. Every kind here must have a matching
	// agent definition embedded under internal/atdd/assets/runtime/agents/atdd/.
	//
	// The bindings that emit `failure-kind` are wired —
	// `actions.runCommand` (command-failed) and
	// `actions.validateOutputsAndScopes` (missing-output, scope-diff) —
	// and ExpandParams resolves `${failure-kind}` via its
	// params-then-state scope chain (statemachine/run.go). This test
	// guards the dispatch surface: adding a new kind requires adding a
	// <kind>-fixer.md, and a prompt rename fails this test before
	// runtime sees an unknown agent name.
	wantKinds := []string{
		"unexpected-passing-tests",
		"unexpected-failing-tests",
		"command-failed",
		"missing-output",
		"scope-diff",
	}
	names := map[string]bool{}
	for _, n := range DefaultAgentSet().Names() {
		names[n] = true
	}
	for _, kind := range wantKinds {
		agentName := kind + "-fixer"
		if !names[agentName] {
			t.Errorf("missing agent %q for failure-kind %q", agentName, kind)
		}
	}
}

func TestPrompt_ESCCFormat(t *testing.T) {
	// Only the agents that author an ESCC section themselves carry the pinned
	// escc-format chunk, appended after the body.
	for _, name := range DefaultAgentSet().Names() {
		t.Run(name, func(t *testing.T) {
			body, err := DefaultAgentSet().Prompt(name)
			if err != nil {
				t.Fatalf("Prompt: %v", err)
			}
			got := strings.Contains(body, esccFormat)
			if want := esccFormatWriters[name]; got != want {
				t.Errorf("escc-format present = %v, want %v", got, want)
			}
		})
	}
	if !esccFormatWriters["legacy-use-case-spec-writer"] {
		t.Errorf("legacy-use-case-spec-writer must carry the escc-format chunk")
	}
}

func TestPrompt_FixerPreamble(t *testing.T) {
	// The five failure-kind fixers share the fixer-preamble chunk (the git
	// read-carve-out + one-attempt/approval-gated/stay-in-scope contract),
	// prepended between scope.md and the body. Every other agent must NOT
	// carry it — the chunk speaks in fixer-only terms ("the caller
	// re-validates after you exit"). Walking Names() keeps the assertion
	// honest as agents are added: a new `*-fixer` is covered for free, and
	// a non-fixer that accidentally grew the chunk fails here.
	for _, name := range DefaultAgentSet().Names() {
		t.Run(name, func(t *testing.T) {
			body, err := DefaultAgentSet().Prompt(name)
			if err != nil {
				t.Fatalf("Prompt: %v", err)
			}
			got := strings.Contains(body, fixerPreamble)
			want := strings.HasSuffix(name, "-fixer")
			if got != want {
				t.Errorf("fixer-preamble present = %v, want %v", got, want)
			}
		})
	}
}

func TestPrompt_AdversarialReview(t *testing.T) {
	// Every *-reviewer shares the adversarial-review chunk, prepended between
	// scope.md and the body; no other agent carries it.
	reviewers := 0
	for _, name := range DefaultAgentSet().Names() {
		t.Run(name, func(t *testing.T) {
			body, err := DefaultAgentSet().Prompt(name)
			if err != nil {
				t.Fatalf("Prompt: %v", err)
			}
			got := strings.Contains(body, adversarialReview)
			want := strings.HasSuffix(name, "-reviewer")
			if got != want {
				t.Errorf("adversarial-review present = %v, want %v", got, want)
			}
		})
		if strings.HasSuffix(name, "-reviewer") {
			reviewers++
		}
	}
	if reviewers != 1 {
		t.Errorf("found %d *-reviewer agents, want 1 (code-architecture; the story flow's reviewers were dropped, optivem/gh-optivem#284)", reviewers)
	}
}

func TestPrompt_GreenTouchList(t *testing.T) {
	// Only the six GREEN implementers carry the touch-list chunk; RED agents,
	// fixers and the rest must not.
	for _, name := range DefaultAgentSet().Names() {
		t.Run(name, func(t *testing.T) {
			body, err := DefaultAgentSet().Prompt(name)
			if err != nil {
				t.Fatalf("Prompt: %v", err)
			}
			if got := strings.Contains(body, touchList); got != greenImplementers[name] {
				t.Errorf("touch-list present = %v, want %v", got, greenImplementers[name])
			}
		})
	}
	for name := range greenImplementers {
		if _, err := DefaultAgentSet().Prompt(name); err != nil {
			t.Errorf("greenImplementers lists %q but no such agent: %v", name, err)
		}
	}
}

func TestPrompt_SystemImplementer_ContradictoryTestsHalt(t *testing.T) {
	// Pins the contradictory-tests halt doctrine into the
	// system-implementer prompt (plan 20260623-1346). When an acceptance
	// suite is internally contradictory — a pre-existing test asserts the
	// old rule, the new test the new one — no system-code change can green
	// both. The implementer must emit the scope-exception envelope with its
	// diagnosis and make NO edit, rather than greening a subset (the silent
	// revert + wandering human-gate halt this replaces, run #76). This test
	// guards the doctrine at build time: a careless edit that drops the halt
	// instruction, the read-time detection, or either hard prohibition fails
	// here instead of regressing to the #76 failure mode in production.
	body, err := DefaultAgentSet().Prompt("system-implementer")
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	// Load-bearing phrases — the halt itself, read-time detection, and the
	// two prohibitions (no revert of a same-ticket commit, no guessing a
	// side). Asserted on the inner text (no `**` markers) so a formatting
	// tweak does not break the contract.
	wantPhrases := []string{
		"Contradictory tests — halt, do not pick a side",
		"read-time detection",
		"scope-exception envelope",
		"Never green a subset by working against a same-ticket dispatch",
		"Do not guess a side",
	}
	for _, phrase := range wantPhrases {
		if !strings.Contains(body, phrase) {
			t.Errorf("system-implementer prompt missing contradictory-tests doctrine phrase: %q", phrase)
		}
	}
}

// The agents that draw and build a story's screens follow the approved prototype
// (optivem/gh-optivem#616): the prototype decides the look, the story the behaviour.
func TestPrompts_ScreensFollowTheApprovedPrototype(t *testing.T) {
	for agent, phrases := range map[string][]string{
		"acceptance-criteria-writer": {
			"name that file in the line above the wireframe",
			"draw nothing that is only in the prototype",
			"follows the style of the prototype's other screens",
			"the real screen wins over its prototype",
		},
		"system-implementer": {
			"layout, colours, fonts, spacing and components",
			"Add no behaviour that is only in a prototype",
			"follow the style of the prototype's other screens",
			"use the most common variant",
			"it keeps its look",
			"shared parts of the system",
			"add one only when none fits",
			"build only what this story needs",
			"Never copy the prototype's code as it is",
		},
	} {
		body, err := DefaultAgentSet().Prompt(agent)
		if err != nil {
			t.Fatalf("Prompt(%s): %v", agent, err)
		}
		body = strings.Join(strings.Fields(body), " ")
		for _, phrase := range phrases {
			if !strings.Contains(body, phrase) {
				t.Errorf("%s prompt lacks %q", agent, phrase)
			}
		}
	}
}

func TestPrompt_StripsFrontmatter(t *testing.T) {
	// The dispatched prompt must NOT contain the frontmatter — it
	// would confuse the agent (and waste tokens). Walk every embedded
	// agent so a future prompt that adopts frontmatter is covered for
	// free.
	for _, name := range DefaultAgentSet().Names() {
		t.Run(name, func(t *testing.T) {
			body, err := DefaultAgentSet().Prompt(name)
			if err != nil {
				t.Fatalf("Prompt: %v", err)
			}
			// The shared preamble is prepended, so search past it.
			afterPreamble := strings.TrimPrefix(body, sharedPreamble+"\n\n")
			if strings.HasPrefix(afterPreamble, "---") {
				t.Errorf("prompt body still starts with frontmatter marker:\n%s", afterPreamble[:120])
			}
		})
	}
}

// optivem/gh-optivem#308: the characterize spec writer adds the external
// systems it finds to the use case diagram as secondary actors.
func TestPrompt_SpecWriterAddsExternalSystemsAsSecondaryActors(t *testing.T) {
	body, err := DefaultAgentSet().Prompt("legacy-use-case-spec-writer")
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	for _, want := range []string{"as a **secondary actor** of `${use-case-id}`", "the secondary actors of `${use-case-id}` in its use case diagram"} {
		if !strings.Contains(body, want) {
			t.Errorf("legacy-use-case-spec-writer prompt lacks %q", want)
		}
	}
}

// TestRenamedAgents: the old name of a renamed agent gives the new one's prompt
// and tuning (optivem/gh-optivem#569).
func TestRenamedAgents(t *testing.T) {
	set := DefaultAgentSet()
	for old, name := range RenamedAgents {
		want, err := set.Prompt(name)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := set.Prompt(old); err != nil || got != want {
			t.Errorf("Prompt(%q) is not the prompt of %q: %v", old, name, err)
		}
		if _, err := set.LoadTuning(old); err != nil {
			t.Errorf("LoadTuning(%q): %v", old, err)
		}
	}
}

// TestPrompt_PreparerWritesOnlyQuestions: the preparer never drafts acceptance
// criteria, also not for a story with no open question
// (optivem/gh-optivem#587).
func TestPrompt_PreparerWritesOnlyQuestions(t *testing.T) {
	p, err := DefaultAgentSet().Prompt("acceptance-criteria-preparer")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"You write open questions, never acceptance criteria", "A story with no open\nquestion goes to them all the same", "Change nothing in it"} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
	for _, banned := range []string{"outine", "Write up", "GIVEN-WHEN-THEN", "Tag every"} {
		if strings.Contains(p, banned) {
			t.Errorf("the prompt still says %q", banned)
		}
	}
}

// TestPrompt_CriteriaWriterWorksFromTheExampleMap: the acceptance criteria
// writer gets the example map only, and a gap is a question for the reviewer
// (optivem/gh-optivem#592).
func TestPrompt_CriteriaWriterWorksFromTheExampleMap(t *testing.T) {
	p, err := DefaultAgentSet().Prompt("acceptance-criteria-writer")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"is your only source of what the story", "Do not read the ticket", "never something you fill in", "one `Rule:` per rule of the map", "one `Scenario:` per example", "wireframe"} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
}

// TestPrompt_DriverWritersUseSoftReads: every agent that writes the system
// drivers (and the DSL over them) reads a UI element the story hasn't built
// yet without waiting, so the switched-on tests that share the method keep
// passing (optivem/gh-optivem#585).
func TestPrompt_DriverWritersUseSoftReads(t *testing.T) {
	set := DefaultAgentSet()
	for _, name := range []string{"story-test-writer", "system-driver-adapter-implementer", "system-driver-adapter-updater", "dsl-implementer"} {
		body, err := set.Prompt(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, want := range []string{"soft read", "hasn't built yet", "`readTextIfPresent`", "`readAttributeIfPresent`", "switched-on tests", "no feature flag", "Before (", "After"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: the prompt does not say %q", name, want)
			}
		}
	}
}

// TestPrompt_PrototyperKeepsItsRulesInLaterRounds: a continued feedback round
// brings only the feedback and the changed files, so the first prompt has to
// say that its rules stay (optivem/gh-optivem#629).
func TestPrompt_PrototyperKeepsItsRulesInLaterRounds(t *testing.T) {
	p, err := NewAgentSet("runtime/agents/kickoff").Prompt("ux-prototyper")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"A later message in this session may bring only new feedback", "All these instructions still apply then", "Read those files again"} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
}

// TestPrompt_PrototyperRepliesToMessages: the replies file is the one place
// outside the prototype it may write (optivem/gh-optivem#627).
func TestPrompt_PrototyperRepliesToMessages(t *testing.T) {
	p, err := NewAgentSet("runtime/agents/kickoff").Prompt("ux-prototyper")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"goes here and nowhere else, except the replies file", "Write it only when the feedback holds numbered messages", "the reviewer's messages point at them"} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
}

// TestPrompt_PrototyperSharesTheRepeatedParts: a comment on a part that repeats
// is one small edit, also in imported prototypes (optivem/gh-optivem#659).
func TestPrompt_PrototyperSharesTheRepeatedParts(t *testing.T) {
	p, err := NewAgentSet("runtime/agents/kickoff").Prompt("ux-prototyper")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"(menu, header, footer, the \"Prototype only\" bar) once, in `prototype.js`, and have every screen use it",
		"small shared functions in `prototype.js` for behaviour that repeats, such as showing a list, a status or a count",
		"No build step, no framework",
		"must open by double-clicking `index.html`",
		"Keep each screen's own headings, labels, fields and buttons in its own HTML file",
		"Use JavaScript only for data, state and the parts and behaviour that repeat across screens",
		"an empty element with an `id` for each shared part",
		"`<nav id=\"menu\"></nav>`",
		"or a link in the shared menu, use the `id` of the element in the HTML that holds it",
		"Apply a comment on a shared part in the shared code, for all screens",
		"unless it asks for that screen only",
		"when you build on them and when you change them after feedback",
		"The look, the labels, the entry page, the file names and the behaviour of the existing scripts stay the same",
		"exactly as they are stay unchanged until the user asks for a change",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
	if strings.Contains(p, "use JavaScript only for data and state:") {
		t.Error("the prompt still forbids shared parts made by a script")
	}
}

// TestPrompt_PrototyperKeepsOneSharedStyle: the prototype is made consistent
// before the user approves them (optivem/gh-optivem#617).
func TestPrompt_PrototyperKeepsOneSharedStyle(t *testing.T) {
	p, err := NewAgentSet("runtime/agents/kickoff").Prompt("ux-prototyper")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"common parts (buttons, forms, tables, messages, page layout) once in `style.css`",
		"use only those on every screen: no inline styles and no one-off colours or sizes",
		"keep their style",
		"use the most common variant and name the differences in your final message",
		"also after feedback, compare all screens and fix what is inconsistent",
		"Say in your final message what you fixed",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
}
