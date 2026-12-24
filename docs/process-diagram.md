# ATDD Process Flow

> Generated from `internal/atdd/process/process-flow.yaml` by `internal/atdd/runtime/diagram`. Do not edit by hand — edit the YAML and regenerate via `gh optivem process show > docs/process-diagram.md`.

Each section corresponds to one named process in the YAML. Nodes that call a sub-flow appear as boxes pointing at the linked sub-process's heading.

## Legend

Node **shape** encodes the node type; **fill color** encodes the executor; **border color** (orthogonal) encodes the TDD stage where the author marked one.

- `(( ))` — start / end (plain start or end; empty circle, descriptive name lives in the YAML). Start vs end is read from position in the flow — start has no incoming edge, end has no outgoing edge.
- `((⚡))` — halt (exceptional exit; red border). Two flavors: **Unknown** (defensive guard — an unhandled branch fired; should never happen at runtime) and **Rejected** (hard-abort — a runtime condition that intentionally halts the run, e.g. agent output rejected post-approve). The descriptive name is in the YAML source; the diagram keeps the icon small.
- `{diamond}` — branch (decision)
- `[[subroutine]]` — service task — mechanical, automated step (white)
- `[rectangle]` — user task — LLM agent (dark blue) or human (yellow); rectangles that call a sub-flow are unfilled and link to a sub-process heading
- `[/skewed/]` — published outputs of a process (dashed border)
- **TDD-stage border** — red = RED (failing test), green = GREEN (test passes), blue = REFACTOR (improve without changing behaviour). Only applied where the call site explicitly plays that role.

```mermaid
flowchart LR
    EVT(( ))
    ERR((⚡))
    GW{Branch}
    SVC[["Service Task (Automated)"]]
    AGT["User Task (LLM Agent)"]
    HUM["User Task (Human)"]
    CALL[Calls the sub-flow — sub-process]
    TDDR[RED step]
    TDDG[GREEN step]
    TDDF[REFACTOR step]
    OUT[/Outputs/]

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class SVC serviceNode

    classDef agentNode fill:#004085,stroke:#002752,stroke-width:2px,color:#ffffff
    class AGT agentNode

    classDef humanNode fill:#ffeb3b,stroke:#fbc02d,stroke-width:2px,color:#000000
    class HUM humanNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class ERR errorEndNode

    classDef tddRedNode stroke:#dc3545,stroke-width:3px
    class TDDR tddRedNode

    classDef tddGreenNode stroke:#28a745,stroke-width:3px
    class TDDG tddGreenNode

    classDef tddRefactorNode stroke:#007bff,stroke-width:3px
    class TDDF tddRefactorNode

    classDef outputNode fill:#e7f0ff,stroke:#004085,stroke-width:1px,stroke-dasharray:4 2,color:#000000
    class OUT outputNode
```

## Main

```mermaid
flowchart TD
    START(( ))
    IMPLEMENT_TICKET[Implement Ticket]
    END(( ))

    START --> IMPLEMENT_TICKET
    IMPLEMENT_TICKET --> END
```

## Refine Ticket

```mermaid
flowchart TD
    PREPARE_BUSINESS_NEEDS[Prepare Business Needs]
    DISCOVER_BUSINESS_NEEDS[Discover Business Needs]
    WRITE_ACCEPTANCE_CRITERIA[Write Acceptance Criteria]
    REVIEW_ACCEPTANCE_CRITERIA[Review Acceptance Criteria]
    REFINE_TICKET_END(( ))

    PREPARE_BUSINESS_NEEDS --> DISCOVER_BUSINESS_NEEDS
    DISCOVER_BUSINESS_NEEDS --> WRITE_ACCEPTANCE_CRITERIA
    WRITE_ACCEPTANCE_CRITERIA --> REVIEW_ACCEPTANCE_CRITERIA
    REVIEW_ACCEPTANCE_CRITERIA --> REFINE_TICKET_END
```

## Implement Ticket

```mermaid
flowchart TD
    SETUP_TESTS[Setup Tests]
    MARK_IN_PROGRESS[[Mark IN PROGRESS]]
    PARSE_TICKET[[Parse Ticket]]
    GATE_TICKET_KIND{Ticket Kind?}
    MERGE_STORY_INTO_USE_CASES[Merge Story Into Use Cases]
    CHANGE_SYSTEM_BEHAVIOR[Change System Behavior]
    GATE_TASK_SUBTYPE{Task Subtype?}
    UNKNOWN_TICKET_KIND((⚡))
    GATE_STORY_STATUS{Story?}
    COVER_SYSTEM_BEHAVIOR[Cover System Behavior]
    REDESIGN_SYSTEM_STRUCTURE[Redesign System Structure]
    REDESIGN_EXTERNAL_SYSTEM_STRUCTURE[Redesign External System Structure]
    REFACTOR_SYSTEM_STRUCTURE[Refactor System Structure]
    REFACTOR_TEST_STRUCTURE["Refactor Test Structure<br/>tidy-opt-in = true"]
    UNKNOWN_TASK_SUBTYPE((⚡))
    IMPLEMENT_STORY_END(( ))
    MARK_IN_ACCEPTANCE[[Mark IN ACCEPTANCE]]
    IMPLEMENT_TICKET_END(( ))

    SETUP_TESTS --> MARK_IN_PROGRESS
    MARK_IN_PROGRESS --> PARSE_TICKET
    PARSE_TICKET --> GATE_TICKET_KIND
    GATE_TICKET_KIND -- Story --> MERGE_STORY_INTO_USE_CASES
    MERGE_STORY_INTO_USE_CASES --> CHANGE_SYSTEM_BEHAVIOR
    GATE_TICKET_KIND -- Bug --> CHANGE_SYSTEM_BEHAVIOR
    GATE_TICKET_KIND -- Task --> GATE_TASK_SUBTYPE
    GATE_TICKET_KIND --> UNKNOWN_TICKET_KIND
    GATE_TASK_SUBTYPE -- Legacy Coverage --> COVER_SYSTEM_BEHAVIOR
    GATE_TASK_SUBTYPE -- System Redesign --> REDESIGN_SYSTEM_STRUCTURE
    GATE_TASK_SUBTYPE -- External System Redesign --> REDESIGN_EXTERNAL_SYSTEM_STRUCTURE
    GATE_TASK_SUBTYPE -- System Refactor --> REFACTOR_SYSTEM_STRUCTURE
    GATE_TASK_SUBTYPE -- Test Refactor --> REFACTOR_TEST_STRUCTURE
    GATE_TASK_SUBTYPE --> UNKNOWN_TASK_SUBTYPE
    CHANGE_SYSTEM_BEHAVIOR --> GATE_STORY_STATUS
    GATE_STORY_STATUS -- Story --> IMPLEMENT_STORY_END
    GATE_STORY_STATUS --> MARK_IN_ACCEPTANCE
    COVER_SYSTEM_BEHAVIOR --> MARK_IN_ACCEPTANCE
    REDESIGN_SYSTEM_STRUCTURE --> MARK_IN_ACCEPTANCE
    REDESIGN_EXTERNAL_SYSTEM_STRUCTURE --> MARK_IN_ACCEPTANCE
    REFACTOR_SYSTEM_STRUCTURE --> MARK_IN_ACCEPTANCE
    REFACTOR_TEST_STRUCTURE --> MARK_IN_ACCEPTANCE
    MARK_IN_ACCEPTANCE --> IMPLEMENT_TICKET_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class MARK_IN_ACCEPTANCE,MARK_IN_PROGRESS,PARSE_TICKET serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class UNKNOWN_TASK_SUBTYPE,UNKNOWN_TICKET_KIND errorEndNode
```

## Refactor

```mermaid
flowchart TD
    GATE_REFACTOR_TYPE_CHOICE{Refactor Type?}
    REFACTOR_SYSTEM_STRUCTURE[Refactor System Structure]
    REFACTOR_TEST_STRUCTURE[Refactor Test Structure]
    REDESIGN_SYSTEM_STRUCTURE[Redesign System Structure]
    REDESIGN_EXTERNAL_SYSTEM_STRUCTURE[Redesign External System Structure]
    REVIEW_CODE_AND_ARCHITECTURE["Code & Architecture Review"]
    REFACTOR_TOP_END(( ))

    GATE_REFACTOR_TYPE_CHOICE -- Refactor System Structure --> REFACTOR_SYSTEM_STRUCTURE
    GATE_REFACTOR_TYPE_CHOICE -- Refactor Test Structure --> REFACTOR_TEST_STRUCTURE
    GATE_REFACTOR_TYPE_CHOICE -- Redesign System Structure --> REDESIGN_SYSTEM_STRUCTURE
    GATE_REFACTOR_TYPE_CHOICE -- Redesign External System Structure --> REDESIGN_EXTERNAL_SYSTEM_STRUCTURE
    GATE_REFACTOR_TYPE_CHOICE -- Review Code and Architecture --> REVIEW_CODE_AND_ARCHITECTURE
    GATE_REFACTOR_TYPE_CHOICE -- None --> REFACTOR_TOP_END
    REFACTOR_SYSTEM_STRUCTURE --> GATE_REFACTOR_TYPE_CHOICE
    REFACTOR_TEST_STRUCTURE --> GATE_REFACTOR_TYPE_CHOICE
    REDESIGN_SYSTEM_STRUCTURE --> GATE_REFACTOR_TYPE_CHOICE
    REDESIGN_EXTERNAL_SYSTEM_STRUCTURE --> GATE_REFACTOR_TYPE_CHOICE
    REVIEW_CODE_AND_ARCHITECTURE --> GATE_REFACTOR_TYPE_CHOICE
```

## Characterize Legacy System

```mermaid
flowchart TD
    RECORD_START_COMMITS[[Record System Start Commits]]
    READ_COVERAGE_BASELINE[[Read the Coverage Baseline]]
    START_SYSTEM[Start System Once — see § start-system]
    CHECK_BASELINE_TESTS[["Run the Existing Tests; a Red One Goes to a Person"]]
    FIND_COVERAGE_GAP[[Find the Coverage Gap]]
    GATE_COVERAGE_GAP_LEFT{Anything to Scan for New Use Cases?}
    USE_CASE_DIAGRAM["Write the Use Case Diagram and Have It Confirmed in a PR — see § write-and-review-legacy-use-case-diagram<br/>pr-body = The use cases of the legacy system, each with a proposed priority (1 is the most important), written from the source code. Merge this PR to confirm the use cases and their priorities; characterize then goes on with the first use case. Edit the priorities on the branch before merging to change the order. Close it unmerged to hand the run to a human; to have the diagram written again, close it and delete its branch, then run characterize again.<br/>pr-title = Characterize: use case diagram and priorities"]
    PICK_USE_CASE[[Pick the Highest-Priority Uncovered Use Case]]
    GATE_USE_CASE_LEFT{Use Case Left?}
    CHARACTERIZE_USE_CASE[Characterize This Use Case — see § characterize-use-case]
    FINAL_SAFETY_GATE[Final Safety Gate — see § verify-system-unchanged]
    STOP_SYSTEM[Stop System]
    CHARACTERIZE_END(( ))

    RECORD_START_COMMITS --> READ_COVERAGE_BASELINE
    READ_COVERAGE_BASELINE --> START_SYSTEM
    START_SYSTEM --> CHECK_BASELINE_TESTS
    CHECK_BASELINE_TESTS --> FIND_COVERAGE_GAP
    FIND_COVERAGE_GAP --> GATE_COVERAGE_GAP_LEFT
    GATE_COVERAGE_GAP_LEFT -- Yes --> USE_CASE_DIAGRAM
    GATE_COVERAGE_GAP_LEFT -- No --> PICK_USE_CASE
    USE_CASE_DIAGRAM --> PICK_USE_CASE
    PICK_USE_CASE --> GATE_USE_CASE_LEFT
    GATE_USE_CASE_LEFT -- Yes --> CHARACTERIZE_USE_CASE
    GATE_USE_CASE_LEFT -- No --> FINAL_SAFETY_GATE
    CHARACTERIZE_USE_CASE --> FINAL_SAFETY_GATE
    FINAL_SAFETY_GATE --> STOP_SYSTEM
    STOP_SYSTEM --> CHARACTERIZE_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_BASELINE_TESTS,FIND_COVERAGE_GAP,PICK_USE_CASE,READ_COVERAGE_BASELINE,RECORD_START_COMMITS serviceNode
```

## Prepare Business Needs

```mermaid
flowchart TD
    MARK_IN_REFINEMENT[[Mark BUSINESS NEEDS IN PREPARATION]]
    WRITE_REFINEMENT_FILE[[Write the Agent's Copy of the Ticket]]
    FIND_OPEN_QUESTIONS[Find Open Questions]
    GATE_PREPARATION_APPROVED{Preparation Done?}
    RECORD_PREPARATION[[Write the Preparation on the Ticket]]
    RETURN_TO_SELECTED[[Return to SELECTED]]
    MARK_BUSINESS_NEEDS_PREPARED[[Mark BUSINESS NEEDS PREPARED]]
    PREPARATION_DECLINED((⚡))
    PREPARE_BUSINESS_NEEDS_END(( ))

    MARK_IN_REFINEMENT --> WRITE_REFINEMENT_FILE
    WRITE_REFINEMENT_FILE --> FIND_OPEN_QUESTIONS
    FIND_OPEN_QUESTIONS --> GATE_PREPARATION_APPROVED
    GATE_PREPARATION_APPROVED -- Approved --> RECORD_PREPARATION
    GATE_PREPARATION_APPROVED -- Rejected --> RETURN_TO_SELECTED
    RECORD_PREPARATION --> MARK_BUSINESS_NEEDS_PREPARED
    MARK_BUSINESS_NEEDS_PREPARED --> PREPARE_BUSINESS_NEEDS_END
    RETURN_TO_SELECTED --> PREPARATION_DECLINED

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class MARK_BUSINESS_NEEDS_PREPARED,MARK_IN_REFINEMENT,RECORD_PREPARATION,RETURN_TO_SELECTED,WRITE_REFINEMENT_FILE serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class PREPARATION_DECLINED errorEndNode
```

## Discover Business Needs

```mermaid
flowchart TD
    LOAD_PREPARATION[[Read the Preparation from the Ticket]]
    CLAIM_BUSINESS_NEEDS_DISCOVERY[[Mark BUSINESS NEEDS IN DISCOVERY]]
    HOLD_DISCOVERY[Hold the Discovery — see § hold-business-needs-discovery]
    GATE_DISCOVERY_ENDED{Three Amigos Say It Is Done?}
    CHECK_DISCOVERY[[Check That Nothing Is Open]]
    KEEP_UNFINISHED_DISCOVERY[[Keep What Is Settled and Open on the Ticket]]
    GATE_DISCOVERY_COMPLETE{No Open Question Left?}
    RETURN_TO_BUSINESS_NEEDS_PREPARED[[Return to BUSINESS NEEDS PREPARED]]
    CONFIRM_USE_CASE_AND_RELATED[[Confirm Use Case and Close Stories]]
    DISCOVERY_NOT_FINISHED((⚡))
    CHECK_USE_CASE_COVERAGE[[Block on Cover-Legacy If the Use Case Has No Tests]]
    RECORD_EXAMPLE_MAP[[Write the Example Map on the Ticket]]
    MARK_BUSINESS_NEEDS_DISCOVERED[[Mark BUSINESS NEEDS DISCOVERED]]
    DISCOVER_BUSINESS_NEEDS_END(( ))

    LOAD_PREPARATION --> CLAIM_BUSINESS_NEEDS_DISCOVERY
    CLAIM_BUSINESS_NEEDS_DISCOVERY --> HOLD_DISCOVERY
    HOLD_DISCOVERY --> GATE_DISCOVERY_ENDED
    GATE_DISCOVERY_ENDED -- Approved --> CHECK_DISCOVERY
    GATE_DISCOVERY_ENDED -- Rejected --> KEEP_UNFINISHED_DISCOVERY
    CHECK_DISCOVERY --> GATE_DISCOVERY_COMPLETE
    GATE_DISCOVERY_COMPLETE -- Yes --> CONFIRM_USE_CASE_AND_RELATED
    GATE_DISCOVERY_COMPLETE -- No --> HOLD_DISCOVERY
    CONFIRM_USE_CASE_AND_RELATED --> CHECK_USE_CASE_COVERAGE
    CHECK_USE_CASE_COVERAGE --> RECORD_EXAMPLE_MAP
    RECORD_EXAMPLE_MAP --> MARK_BUSINESS_NEEDS_DISCOVERED
    MARK_BUSINESS_NEEDS_DISCOVERED --> DISCOVER_BUSINESS_NEEDS_END
    KEEP_UNFINISHED_DISCOVERY --> RETURN_TO_BUSINESS_NEEDS_PREPARED
    RETURN_TO_BUSINESS_NEEDS_PREPARED --> DISCOVERY_NOT_FINISHED

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_DISCOVERY,CHECK_USE_CASE_COVERAGE,CLAIM_BUSINESS_NEEDS_DISCOVERY,CONFIRM_USE_CASE_AND_RELATED,KEEP_UNFINISHED_DISCOVERY,LOAD_PREPARATION,MARK_BUSINESS_NEEDS_DISCOVERED,RECORD_EXAMPLE_MAP,RETURN_TO_BUSINESS_NEEDS_PREPARED serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class DISCOVERY_NOT_FINISHED errorEndNode
```

## Write Acceptance Criteria

```mermaid
flowchart TD
    LOAD_EXAMPLE_MAP[[Read the Example Map from the Ticket]]
    CLAIM_ACCEPTANCE_CRITERIA[[Mark ACCEPTANCE CRITERIA IN PROGRESS]]
    DRAFT_ACCEPTANCE_CRITERIA[Draft Prototype and Criteria — see § draft-acceptance-criteria]
    GATE_DRAFT_ACCEPTED{Agent's Work Accepted?}
    CHECK_DRAFT[[Check the Draft Against the Example Map]]
    RETURN_TO_BUSINESS_NEEDS_DISCOVERED[[Return to BUSINESS NEEDS DISCOVERED]]
    GATE_DRAFT_COMPLETE{Draft Complete?}
    DRAFT_NOT_WRITTEN((⚡))
    RECORD_DRAFT[[Write the Draft on the Ticket]]
    MARK_ACCEPTANCE_CRITERIA_DRAFTED[[Mark ACCEPTANCE CRITERIA DRAFTED]]
    WRITE_ACCEPTANCE_CRITERIA_END(( ))

    LOAD_EXAMPLE_MAP --> CLAIM_ACCEPTANCE_CRITERIA
    CLAIM_ACCEPTANCE_CRITERIA --> DRAFT_ACCEPTANCE_CRITERIA
    DRAFT_ACCEPTANCE_CRITERIA --> GATE_DRAFT_ACCEPTED
    GATE_DRAFT_ACCEPTED -- Approved --> CHECK_DRAFT
    GATE_DRAFT_ACCEPTED -- Rejected --> RETURN_TO_BUSINESS_NEEDS_DISCOVERED
    CHECK_DRAFT --> GATE_DRAFT_COMPLETE
    GATE_DRAFT_COMPLETE -- Yes --> RECORD_DRAFT
    GATE_DRAFT_COMPLETE -- No --> DRAFT_ACCEPTANCE_CRITERIA
    RECORD_DRAFT --> MARK_ACCEPTANCE_CRITERIA_DRAFTED
    MARK_ACCEPTANCE_CRITERIA_DRAFTED --> WRITE_ACCEPTANCE_CRITERIA_END
    RETURN_TO_BUSINESS_NEEDS_DISCOVERED --> DRAFT_NOT_WRITTEN

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_DRAFT,CLAIM_ACCEPTANCE_CRITERIA,LOAD_EXAMPLE_MAP,MARK_ACCEPTANCE_CRITERIA_DRAFTED,RECORD_DRAFT,RETURN_TO_BUSINESS_NEEDS_DISCOVERED serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class DRAFT_NOT_WRITTEN errorEndNode
```

## Review Acceptance Criteria

```mermaid
flowchart TD
    LOAD_DRAFT[[Read the Draft from the Ticket]]
    CLAIM_ACCEPTANCE_CRITERIA_REVIEW[[Mark ACCEPTANCE CRITERIA IN REVIEW]]
    HOLD_REVIEW[Hold the Review — see § hold-acceptance-criteria-review]
    GATE_CRITERIA_APPROVED{Person Approves?}
    WRITE_APPROVED_CRITERIA[[Write the Approved Criteria to the Ticket]]
    ASK_FOR_CHANGES[[Keep the Draft and Ask What Should Change]]
    GATE_CRITERIA_AGREED{Criteria on the Ticket?}
    GATE_CHANGES_REQUESTED{Change Requested?}
    MARK_ACCEPTANCE_CRITERIA_APPROVED[[Mark ACCEPTANCE CRITERIA APPROVED]]
    RETURN_TO_ACCEPTANCE_CRITERIA_DRAFTED[[Return to ACCEPTANCE CRITERIA DRAFTED]]
    REVIEW_ACCEPTANCE_CRITERIA_END(( ))
    CRITERIA_NOT_APPROVED((⚡))

    LOAD_DRAFT --> CLAIM_ACCEPTANCE_CRITERIA_REVIEW
    CLAIM_ACCEPTANCE_CRITERIA_REVIEW --> HOLD_REVIEW
    HOLD_REVIEW --> GATE_CRITERIA_APPROVED
    GATE_CRITERIA_APPROVED -- Approved --> WRITE_APPROVED_CRITERIA
    GATE_CRITERIA_APPROVED -- Rejected --> ASK_FOR_CHANGES
    WRITE_APPROVED_CRITERIA --> GATE_CRITERIA_AGREED
    GATE_CRITERIA_AGREED -- Yes --> MARK_ACCEPTANCE_CRITERIA_APPROVED
    GATE_CRITERIA_AGREED -- No --> HOLD_REVIEW
    MARK_ACCEPTANCE_CRITERIA_APPROVED --> REVIEW_ACCEPTANCE_CRITERIA_END
    ASK_FOR_CHANGES --> GATE_CHANGES_REQUESTED
    GATE_CHANGES_REQUESTED -- Yes --> HOLD_REVIEW
    GATE_CHANGES_REQUESTED -- No --> RETURN_TO_ACCEPTANCE_CRITERIA_DRAFTED
    RETURN_TO_ACCEPTANCE_CRITERIA_DRAFTED --> CRITERIA_NOT_APPROVED

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class ASK_FOR_CHANGES,CLAIM_ACCEPTANCE_CRITERIA_REVIEW,LOAD_DRAFT,MARK_ACCEPTANCE_CRITERIA_APPROVED,RETURN_TO_ACCEPTANCE_CRITERIA_DRAFTED,WRITE_APPROVED_CRITERIA serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class CRITERIA_NOT_APPROVED errorEndNode
```

## Change System Behavior

```mermaid
flowchart TD
    CHECK_STORY_STAGE[[Where Does the Story Stand?]]
    GATE_STORY_STAGE{Story Stage?}
    CLAIM_STORY_CODE[Story: Claim the Code — see § claim-story]
    CHANGE_SYSTEM_BEHAVIOR_END(( ))
    CLAIM_STORY_TESTS[Story: Claim the Tests — see § claim-story]
    ENABLE_STORY_TESTS[[Enable the Story's Disabled Tests]]
    IMPLEMENT_EXTERNAL_DRIVERS_IF_NEEDED[Implement External Drivers If Needed]
    IMPLEMENT_AND_VERIFY_SYSTEM["Implement System — see § implement-and-verify-system<br/>action = implement-system<br/>layer-suffix = <br/>suite = acceptance<br/>task-name = implement-system"]
    WRITE_STORY_TEST_SIDE["Write Failing Acceptance Tests — see § write-story-test-side<br/>expected-test-result = failure<br/>task-name = write-story-tests"]
    GATE_STORY_AC_POLICY{Story?}
    DISABLE_STORY_TESTS[[Disable the New Tests Until the Story's Code Is Done]]
    CHECK_STORY_CRITERIA_GREEN[[Check Story Criteria Verified]]
    CHECK_REFACTOR_SIGNAL[[Check Static Refactor Signal]]
    COMMIT_DISABLED_TESTS["Commit Disabled Tests — see § commit<br/>category = test-commit<br/>layer = DISABLED TESTS"]
    APPLY_AC_POLICY[[Delete Green Acceptance Criteria]]
    GATE_REFACTOR_SIGNAL{Refactor Signal Fired?}
    PUSH_STORY_TESTS[Story: Push the Tests to Trunk and Wait for Test Review — see § push-story-tests]
    GATE_CRITERIA_DELETED{Criteria deleted?}
    REFACTOR_SYSTEM_STRUCTURE[Refactor System Structure]
    PUSH_STORY_CODE[Story: Push the Code to Trunk and Wait for the Commit Stage — see § push-story-code]
    COMMIT_AC_POLICY["Commit Acceptance Criteria Deletion — see § commit<br/>category = test-commit<br/>layer = ACCEPTANCE CRITERIA DELETION"]

    CHECK_STORY_STAGE --> GATE_STORY_STAGE
    GATE_STORY_STAGE -- Code --> CLAIM_STORY_CODE
    GATE_STORY_STAGE -- Done --> CHANGE_SYSTEM_BEHAVIOR_END
    GATE_STORY_STAGE --> CLAIM_STORY_TESTS
    CLAIM_STORY_TESTS --> IMPLEMENT_EXTERNAL_DRIVERS_IF_NEEDED
    IMPLEMENT_EXTERNAL_DRIVERS_IF_NEEDED --> WRITE_STORY_TEST_SIDE
    WRITE_STORY_TEST_SIDE --> DISABLE_STORY_TESTS
    DISABLE_STORY_TESTS --> COMMIT_DISABLED_TESTS
    COMMIT_DISABLED_TESTS --> PUSH_STORY_TESTS
    PUSH_STORY_TESTS --> CLAIM_STORY_CODE
    CLAIM_STORY_CODE --> ENABLE_STORY_TESTS
    ENABLE_STORY_TESTS --> IMPLEMENT_AND_VERIFY_SYSTEM
    IMPLEMENT_AND_VERIFY_SYSTEM --> GATE_STORY_AC_POLICY
    GATE_STORY_AC_POLICY -- Story --> CHECK_STORY_CRITERIA_GREEN
    CHECK_STORY_CRITERIA_GREEN --> APPLY_AC_POLICY
    GATE_STORY_AC_POLICY --> CHECK_REFACTOR_SIGNAL
    APPLY_AC_POLICY --> GATE_CRITERIA_DELETED
    GATE_CRITERIA_DELETED -- Yes --> COMMIT_AC_POLICY
    GATE_CRITERIA_DELETED -- No --> CHECK_REFACTOR_SIGNAL
    COMMIT_AC_POLICY --> CHECK_REFACTOR_SIGNAL
    CHECK_REFACTOR_SIGNAL --> GATE_REFACTOR_SIGNAL
    GATE_REFACTOR_SIGNAL -- Yes --> REFACTOR_SYSTEM_STRUCTURE
    GATE_REFACTOR_SIGNAL -- No --> PUSH_STORY_CODE
    REFACTOR_SYSTEM_STRUCTURE --> PUSH_STORY_CODE
    PUSH_STORY_CODE --> CHANGE_SYSTEM_BEHAVIOR_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class APPLY_AC_POLICY,CHECK_REFACTOR_SIGNAL,CHECK_STORY_CRITERIA_GREEN,CHECK_STORY_STAGE,DISABLE_STORY_TESTS,ENABLE_STORY_TESTS serviceNode

    classDef tddRedNode stroke:#dc3545,stroke-width:3px
    class CLAIM_STORY_TESTS,COMMIT_DISABLED_TESTS,DISABLE_STORY_TESTS,IMPLEMENT_EXTERNAL_DRIVERS_IF_NEEDED,PUSH_STORY_TESTS,WRITE_STORY_TEST_SIDE tddRedNode

    classDef tddGreenNode stroke:#28a745,stroke-width:3px
    class APPLY_AC_POLICY,CHECK_STORY_CRITERIA_GREEN,CLAIM_STORY_CODE,COMMIT_AC_POLICY,ENABLE_STORY_TESTS,IMPLEMENT_AND_VERIFY_SYSTEM tddGreenNode

    classDef tddRefactorNode stroke:#007bff,stroke-width:3px
    class CHECK_REFACTOR_SIGNAL,PUSH_STORY_CODE,REFACTOR_SYSTEM_STRUCTURE tddRefactorNode
```

## Cover System Behavior

```mermaid
flowchart TD
    IMPLEMENT_EXTERNAL_DRIVERS_IF_NEEDED[Implement External Drivers If Needed]
    WRITE_ACCEPTANCE_TESTS_AND_SYSTEM_ADAPTERS["Write Passing Acceptance Tests — see § write-acceptance-tests-and-system-adapters<br/>expected-test-result = success<br/>verify-mode = green-when-complete"]
    COVER_END(( ))

    IMPLEMENT_EXTERNAL_DRIVERS_IF_NEEDED --> WRITE_ACCEPTANCE_TESTS_AND_SYSTEM_ADAPTERS
    WRITE_ACCEPTANCE_TESTS_AND_SYSTEM_ADAPTERS --> COVER_END

    classDef tddGreenNode stroke:#28a745,stroke-width:3px
    class IMPLEMENT_EXTERNAL_DRIVERS_IF_NEEDED,WRITE_ACCEPTANCE_TESTS_AND_SYSTEM_ADAPTERS tddGreenNode
```

## Redesign System Structure

```mermaid
flowchart TD
    RECORD_BEHAVIOUR_BASE[[Record Behaviour Base]]
    UPDATE_SYSTEM_DRIVER_ADAPTERS[Update System Driver Adapters]
    IMPLEMENT_AND_VERIFY_SYSTEM["Update System — see § implement-and-verify-system<br/>action = update-system<br/>layer-suffix = <br/>suite = <br/>task-name = update-system<br/>test-names = "]
    CHECK_BEHAVIOUR_UNCHANGED[[Check Acceptance Tests and DSL Interface Unchanged]]
    GATE_BEHAVIOUR_UNCHANGED{Behaviour Unchanged?}
    REDESIGN_END(( ))
    BEHAVIOUR_CHANGED_HALT((⚡))

    RECORD_BEHAVIOUR_BASE --> UPDATE_SYSTEM_DRIVER_ADAPTERS
    UPDATE_SYSTEM_DRIVER_ADAPTERS --> IMPLEMENT_AND_VERIFY_SYSTEM
    IMPLEMENT_AND_VERIFY_SYSTEM --> CHECK_BEHAVIOUR_UNCHANGED
    CHECK_BEHAVIOUR_UNCHANGED --> GATE_BEHAVIOUR_UNCHANGED
    GATE_BEHAVIOUR_UNCHANGED -- Yes --> REDESIGN_END
    GATE_BEHAVIOUR_UNCHANGED -- No --> BEHAVIOUR_CHANGED_HALT

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_BEHAVIOUR_UNCHANGED,RECORD_BEHAVIOUR_BASE serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class BEHAVIOUR_CHANGED_HALT errorEndNode

    classDef tddRedNode stroke:#dc3545,stroke-width:3px
    class UPDATE_SYSTEM_DRIVER_ADAPTERS tddRedNode

    classDef tddGreenNode stroke:#28a745,stroke-width:3px
    class IMPLEMENT_AND_VERIFY_SYSTEM tddGreenNode
```

## Refactor System Structure

```mermaid
flowchart TD
    RECORD_BEHAVIOUR_BASE[[Record Behaviour Base]]
    RESOLVE_TEST_USE_CASES[[Resolve Use Cases to Verify]]
    IMPLEMENT_AND_VERIFY_SYSTEM["Refactor System — see § implement-and-verify-system<br/>action = refactor-system<br/>layer-suffix = <br/>suite = <br/>task-name = refactor-system<br/>test-names = "]
    CHECK_BEHAVIOUR_UNCHANGED[[Check Acceptance Tests and DSL Interface Unchanged]]
    GATE_BEHAVIOUR_UNCHANGED{Behaviour Unchanged?}
    REFACTOR_SYSTEM_STRUCTURE_END(( ))
    BEHAVIOUR_CHANGED_HALT((⚡))

    RECORD_BEHAVIOUR_BASE --> RESOLVE_TEST_USE_CASES
    RESOLVE_TEST_USE_CASES --> IMPLEMENT_AND_VERIFY_SYSTEM
    IMPLEMENT_AND_VERIFY_SYSTEM --> CHECK_BEHAVIOUR_UNCHANGED
    CHECK_BEHAVIOUR_UNCHANGED --> GATE_BEHAVIOUR_UNCHANGED
    GATE_BEHAVIOUR_UNCHANGED -- Yes --> REFACTOR_SYSTEM_STRUCTURE_END
    GATE_BEHAVIOUR_UNCHANGED -- No --> BEHAVIOUR_CHANGED_HALT

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_BEHAVIOUR_UNCHANGED,RECORD_BEHAVIOUR_BASE,RESOLVE_TEST_USE_CASES serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class BEHAVIOUR_CHANGED_HALT errorEndNode

    classDef tddRefactorNode stroke:#007bff,stroke-width:3px
    class IMPLEMENT_AND_VERIFY_SYSTEM tddRefactorNode
```

## Refactor Test Structure

```mermaid
flowchart TD
    RECORD_BEHAVIOUR_BASE[[Record Behaviour Base]]
    RESOLVE_TEST_USE_CASES[[Resolve Use Cases to Verify]]
    GATE_TIDY_ACCEPTANCE_TESTS{"Tidy Acceptance Tests (Opted In)?"}
    TIDY_AND_REVIEW_TESTS["Tidy Tests and Open the Tests PR — see § tidy-and-review-tests<br/>task-name = tidy-tests"]
    REFACTOR_AND_VERIFY_TESTS["Refactor and Verify Tests<br/>task-name = refactor-tests"]
    CHECK_BEHAVIOUR_UNCHANGED[[Check Acceptance Tests and DSL Interface Unchanged]]
    GATE_BEHAVIOUR_UNCHANGED{Behaviour Unchanged?}
    REFACTOR_TEST_STRUCTURE_END(( ))
    BEHAVIOUR_CHANGED_HALT((⚡))

    RECORD_BEHAVIOUR_BASE --> RESOLVE_TEST_USE_CASES
    RESOLVE_TEST_USE_CASES --> GATE_TIDY_ACCEPTANCE_TESTS
    GATE_TIDY_ACCEPTANCE_TESTS -- Yes --> TIDY_AND_REVIEW_TESTS
    GATE_TIDY_ACCEPTANCE_TESTS --> REFACTOR_AND_VERIFY_TESTS
    REFACTOR_AND_VERIFY_TESTS --> CHECK_BEHAVIOUR_UNCHANGED
    TIDY_AND_REVIEW_TESTS --> CHECK_BEHAVIOUR_UNCHANGED
    CHECK_BEHAVIOUR_UNCHANGED --> GATE_BEHAVIOUR_UNCHANGED
    GATE_BEHAVIOUR_UNCHANGED -- Yes --> REFACTOR_TEST_STRUCTURE_END
    GATE_BEHAVIOUR_UNCHANGED -- No --> BEHAVIOUR_CHANGED_HALT

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_BEHAVIOUR_UNCHANGED,RECORD_BEHAVIOUR_BASE,RESOLVE_TEST_USE_CASES serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class BEHAVIOUR_CHANGED_HALT errorEndNode

    classDef tddRefactorNode stroke:#007bff,stroke-width:3px
    class REFACTOR_AND_VERIFY_TESTS,TIDY_AND_REVIEW_TESTS tddRefactorNode
```

## Implement External Drivers If Needed

```mermaid
flowchart TD
    GATE_TICKET_HAS_ESCC{Ticket Declares External System Contract Criteria?}
    VALIDATE_EXTERNAL_SYSTEMS_REGISTERED[[Validate Touched External Systems Are Registered]]
    IMPLEMENT_EXTERNAL_DRIVERS_END(( ))
    IMPLEMENT_AND_VERIFY_EXTERNAL_DRIVER_ADAPTERS["Implement and Verify External System Driver Adapters Contract Tests<br/>test-category = contract<br/>verify-mode = red"]

    GATE_TICKET_HAS_ESCC -- Yes --> VALIDATE_EXTERNAL_SYSTEMS_REGISTERED
    GATE_TICKET_HAS_ESCC -- No --> IMPLEMENT_EXTERNAL_DRIVERS_END
    VALIDATE_EXTERNAL_SYSTEMS_REGISTERED --> IMPLEMENT_AND_VERIFY_EXTERNAL_DRIVER_ADAPTERS
    IMPLEMENT_AND_VERIFY_EXTERNAL_DRIVER_ADAPTERS --> IMPLEMENT_EXTERNAL_DRIVERS_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class VALIDATE_EXTERNAL_SYSTEMS_REGISTERED serviceNode
```

## Write and Verify Acceptance Tests

```mermaid
flowchart TD
    WRITE_ACCEPTANCE_TESTS_AND_DSL[Write and Verify Channel-Shared Acceptance Tests]
    GATE_SYSTEM_DRIVER_PORTS_CHANGED{System Driver Ports Changed?}
    IMPLEMENT_AND_VERIFY_SYSTEM_DRIVER_ADAPTERS["Implement and Verify System Driver Adapters<br/>layer-suffix = <br/>suite = acceptance<br/>task-name = implement-system-driver-adapters<br/>test-category = acceptance<br/>verify-pending-on = none"]
    WAV_AT_END(( ))

    WRITE_ACCEPTANCE_TESTS_AND_DSL --> GATE_SYSTEM_DRIVER_PORTS_CHANGED
    GATE_SYSTEM_DRIVER_PORTS_CHANGED -- Yes --> IMPLEMENT_AND_VERIFY_SYSTEM_DRIVER_ADAPTERS
    GATE_SYSTEM_DRIVER_PORTS_CHANGED -- No --> WAV_AT_END
    IMPLEMENT_AND_VERIFY_SYSTEM_DRIVER_ADAPTERS --> WAV_AT_END
```

## Write and Verify Channel-Shared Acceptance Tests

```mermaid
flowchart TD
    WRITE_AND_VERIFY_ACCEPTANCE_TEST_CODE["Write and Verify Acceptance Test Code<br/>layer-suffix = <br/>task-name = write-acceptance-tests<br/>test-category = acceptance<br/>verify-pending-on = dsl"]
    VALIDATE_CHANNELS_REGISTERED[[Validate Touched Channels Are Configured]]
    GATE_DSL_PORT_CHANGED{DSL Port Changed?}
    IMPLEMENT_AND_VERIFY_DSL["Implement and Verify DSL<br/>layer-suffix = <br/>suite = acceptance<br/>task-name = implement-dsl<br/>test-category = acceptance<br/>verify-pending-on = system-drivers"]
    WRITE_ACCEPTANCE_TESTS_AND_DSL_END(( ))
    GATE_EXTERNAL_DRIVER_PORT_CHANGED{DSL Touched External Driver Port Files?}
    EXTERNAL_DRIVER_PORT_CHANGED_HALT((⚡))

    WRITE_AND_VERIFY_ACCEPTANCE_TEST_CODE --> VALIDATE_CHANNELS_REGISTERED
    VALIDATE_CHANNELS_REGISTERED --> GATE_DSL_PORT_CHANGED
    GATE_DSL_PORT_CHANGED -- Yes --> IMPLEMENT_AND_VERIFY_DSL
    GATE_DSL_PORT_CHANGED -- No --> WRITE_ACCEPTANCE_TESTS_AND_DSL_END
    IMPLEMENT_AND_VERIFY_DSL --> GATE_EXTERNAL_DRIVER_PORT_CHANGED
    GATE_EXTERNAL_DRIVER_PORT_CHANGED -- Yes --> EXTERNAL_DRIVER_PORT_CHANGED_HALT
    GATE_EXTERNAL_DRIVER_PORT_CHANGED -- No --> WRITE_ACCEPTANCE_TESTS_AND_DSL_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class VALIDATE_CHANNELS_REGISTERED serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class EXTERNAL_DRIVER_PORT_CHANGED_HALT errorEndNode
```

## Write and Verify Acceptance Test Code

```mermaid
flowchart TD
    WRITE_ACCEPTANCE_TESTS[Write Acceptance Tests]
    COMPILE_TESTS[Compile Tests]
    START_SYSTEM["Start System<br/>system-suite = acceptance"]
    GATE_EXPECTED_TEST_RESULT{Expected Test Result?}
    VERIFY_TESTS_PASS_ACCEPTANCE["Verify Acceptance Tests Pass — see § verify-tests-pass<br/>suite = acceptance"]
    VERIFY_TESTS_FAIL_ACCEPTANCE["Verify Acceptance Tests Fail — see § verify-tests-fail<br/>suite = acceptance"]
    UNKNOWN_EXPECTED_TEST_RESULT((⚡))
    COMMIT_TEST_CODE["Commit Test Code — see § commit<br/>category = test-commit"]
    WAV_AT_CODE_END(( ))

    WRITE_ACCEPTANCE_TESTS --> COMPILE_TESTS
    COMPILE_TESTS --> START_SYSTEM
    START_SYSTEM --> GATE_EXPECTED_TEST_RESULT
    GATE_EXPECTED_TEST_RESULT -- Success --> VERIFY_TESTS_PASS_ACCEPTANCE
    GATE_EXPECTED_TEST_RESULT -- Failure --> VERIFY_TESTS_FAIL_ACCEPTANCE
    GATE_EXPECTED_TEST_RESULT --> UNKNOWN_EXPECTED_TEST_RESULT
    VERIFY_TESTS_PASS_ACCEPTANCE --> COMMIT_TEST_CODE
    VERIFY_TESTS_FAIL_ACCEPTANCE --> COMMIT_TEST_CODE
    COMMIT_TEST_CODE --> WAV_AT_CODE_END

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class UNKNOWN_EXPECTED_TEST_RESULT errorEndNode
```

## Implement and Verify DSL

```mermaid
flowchart TD
    IMPLEMENT_TEST_LAYER["Implement DSL Layer — see § implement-test-layer<br/>action = implement-dsl<br/>task-name = implement-dsl"]
    IMPL_DSL_END(( ))

    IMPLEMENT_TEST_LAYER --> IMPL_DSL_END
```

## Implement and Verify System Driver Adapters

```mermaid
flowchart TD
    RESOLVE_CHANNEL[[Resolve Channel]]
    GATE_CHANNEL_TOUCHED{Channel Touched?}
    IMPLEMENT_TEST_LAYER["Implement System Driver Adapter Layer — see § implement-test-layer<br/>action = implement-system-driver-adapters<br/>task-name = implement-system-driver-adapters"]
    CHANNEL_SKIPPED(( ))
    IMPL_SYS_DRIVER_END(( ))

    RESOLVE_CHANNEL --> GATE_CHANNEL_TOUCHED
    GATE_CHANNEL_TOUCHED -- Yes --> IMPLEMENT_TEST_LAYER
    GATE_CHANNEL_TOUCHED -- No --> CHANNEL_SKIPPED
    IMPLEMENT_TEST_LAYER --> IMPL_SYS_DRIVER_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class RESOLVE_CHANNEL serviceNode
```

## Implement and Verify External System Driver Adapters Contract Tests

```mermaid
flowchart TD
    RESOLVE_EXTERNAL_SYSTEM[[Resolve External System]]
    GATE_EXTERNAL_SYSTEM_TOUCHED{External System Touched?}
    WRITE_CONTRACT_TESTS["Write External System Contract Tests<br/>expected-test-result = success"]
    EXTERNAL_SYSTEM_SKIPPED(( ))
    WRITE_STUB_FIDELITY_TESTS["Write External System Stub-Fidelity Tests<br/>expected-test-result = success"]
    GATE_DSL_PORT_CHANGED{DSL Port Changed?}
    IMPLEMENT_AND_VERIFY_DSL["Implement and Verify DSL<br/>expected-test-result = success<br/>suite = contract-real<br/>task-name = implement-dsl<br/>test-category = contract<br/>verify-mode = none"]
    IMPLEMENT_EXTERNAL_SYSTEM_DRIVER_ADAPTERS[Implement External System Driver Adapters]
    RECONCILE_EXTERNAL_CONTRACT_PRODUCER[Reconcile External Contract Producer]
    IMPL_EXT_DRIVER_CT_END(( ))

    RESOLVE_EXTERNAL_SYSTEM --> GATE_EXTERNAL_SYSTEM_TOUCHED
    GATE_EXTERNAL_SYSTEM_TOUCHED -- Yes --> WRITE_CONTRACT_TESTS
    GATE_EXTERNAL_SYSTEM_TOUCHED -- No --> EXTERNAL_SYSTEM_SKIPPED
    WRITE_CONTRACT_TESTS --> WRITE_STUB_FIDELITY_TESTS
    WRITE_STUB_FIDELITY_TESTS --> GATE_DSL_PORT_CHANGED
    GATE_DSL_PORT_CHANGED -- Yes --> IMPLEMENT_AND_VERIFY_DSL
    GATE_DSL_PORT_CHANGED -- No --> IMPLEMENT_EXTERNAL_SYSTEM_DRIVER_ADAPTERS
    IMPLEMENT_AND_VERIFY_DSL --> IMPLEMENT_EXTERNAL_SYSTEM_DRIVER_ADAPTERS
    IMPLEMENT_EXTERNAL_SYSTEM_DRIVER_ADAPTERS --> RECONCILE_EXTERNAL_CONTRACT_PRODUCER
    RECONCILE_EXTERNAL_CONTRACT_PRODUCER --> IMPL_EXT_DRIVER_CT_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class RESOLVE_EXTERNAL_SYSTEM serviceNode
```

## Implement and Verify System

```mermaid
flowchart TD
    RESOLVE_CHANNEL[[Resolve Channel]]
    GATE_CHANNEL_TOUCHED{Channel Touched?}
    RESOLVE_INNER_LOOP[[Resolve Inner Loop]]
    CHANNEL_SKIPPED(( ))
    RUN_ACTION["Run the Configured Agent — see § ${action}"]
    RESOLVE_SYSTEM_START[[Resolve System Start]]
    GATE_SYSTEM_RESTART{Migration or Stub Change?}
    START_SYSTEM[Start the System — see § start-system]
    RESTART_SYSTEM[Restart the System — see § start-system-restart]
    VERIFY_TESTS_PASS[Verify Tests Pass]
    GATE_INNER_LOOP{Inner Loop Mode?}
    COMMIT_SYSTEM["Commit System Changes — see § commit<br/>category = system-commit"]
    VERIFY_INNER_LOOP[Verify Inner Loop]
    INNER_LOOP_TDD_UNSUPPORTED((⚡))
    IMPL_AND_VERIFY_SYSTEM_END(( ))

    RESOLVE_CHANNEL --> GATE_CHANNEL_TOUCHED
    GATE_CHANNEL_TOUCHED -- Yes --> RESOLVE_INNER_LOOP
    GATE_CHANNEL_TOUCHED -- No --> CHANNEL_SKIPPED
    RESOLVE_INNER_LOOP --> RUN_ACTION
    RUN_ACTION --> RESOLVE_SYSTEM_START
    RESOLVE_SYSTEM_START --> GATE_SYSTEM_RESTART
    GATE_SYSTEM_RESTART -- No --> START_SYSTEM
    GATE_SYSTEM_RESTART -- Yes --> RESTART_SYSTEM
    START_SYSTEM --> VERIFY_TESTS_PASS
    RESTART_SYSTEM --> VERIFY_TESTS_PASS
    VERIFY_TESTS_PASS --> GATE_INNER_LOOP
    GATE_INNER_LOOP -- None --> COMMIT_SYSTEM
    GATE_INNER_LOOP -- Test After --> VERIFY_INNER_LOOP
    GATE_INNER_LOOP -- TDD --> INNER_LOOP_TDD_UNSUPPORTED
    VERIFY_INNER_LOOP --> COMMIT_SYSTEM
    COMMIT_SYSTEM --> IMPL_AND_VERIFY_SYSTEM_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class RESOLVE_CHANNEL,RESOLVE_INNER_LOOP,RESOLVE_SYSTEM_START serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class INNER_LOOP_TDD_UNSUPPORTED errorEndNode
```

## Refactor and Verify Tests

```mermaid
flowchart TD
    GATE_TIDY_ACCEPTANCE_TESTS{"Tidy Acceptance Tests (Opted In)?"}
    TIDY_TESTS[Tidy Tests]
    REFACTOR_TESTS[Refactor Tests]
    COMPILE_TESTS[Compile Tests]
    START_SYSTEM[Start System]
    VERIFY_TESTS_PASS["Verify Tests Pass<br/>suite = <br/>test-names = "]
    COMMIT_TESTS["Commit Test Changes — see § commit<br/>category = test-commit<br/>layer = TESTS"]
    REFACTOR_AND_VERIFY_TESTS_END(( ))

    GATE_TIDY_ACCEPTANCE_TESTS -- Yes --> TIDY_TESTS
    GATE_TIDY_ACCEPTANCE_TESTS --> REFACTOR_TESTS
    REFACTOR_TESTS --> COMPILE_TESTS
    TIDY_TESTS --> COMPILE_TESTS
    COMPILE_TESTS --> START_SYSTEM
    START_SYSTEM --> VERIFY_TESTS_PASS
    VERIFY_TESTS_PASS --> COMMIT_TESTS
    COMMIT_TESTS --> REFACTOR_AND_VERIFY_TESTS_END
```

## Implement Test Layer

```mermaid
flowchart TD
    RUN_ACTION["Run the Configured Agent — see § ${action}"]
    COMPILE_TESTS[Compile Tests]
    START_SYSTEM[Start System]
    GATE_EXPECTED_TEST_RESULT{Expected Test Result?}
    VERIFY_TESTS_PASS_FILTERED[Verify Tests Pass]
    VERIFY_TESTS_FAIL_FILTERED[Verify Tests Fail]
    COMMIT_LAYER["Commit Layer Changes — see § commit<br/>category = test-commit"]
    UNKNOWN_EXPECTED_TEST_RESULT((⚡))
    IMPLEMENT_TEST_LAYER_END(( ))

    RUN_ACTION --> COMPILE_TESTS
    COMPILE_TESTS --> START_SYSTEM
    START_SYSTEM --> GATE_EXPECTED_TEST_RESULT
    GATE_EXPECTED_TEST_RESULT -- Success --> VERIFY_TESTS_PASS_FILTERED
    GATE_EXPECTED_TEST_RESULT -- Failure --> VERIFY_TESTS_FAIL_FILTERED
    GATE_EXPECTED_TEST_RESULT -- None --> COMMIT_LAYER
    GATE_EXPECTED_TEST_RESULT --> UNKNOWN_EXPECTED_TEST_RESULT
    VERIFY_TESTS_PASS_FILTERED --> COMMIT_LAYER
    VERIFY_TESTS_FAIL_FILTERED --> COMMIT_LAYER
    COMMIT_LAYER --> IMPLEMENT_TEST_LAYER_END

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class UNKNOWN_EXPECTED_TEST_RESULT errorEndNode
```

## Verify Tests Pass

```mermaid
flowchart TD
    RUN_TESTS[Run Tests]
    GATE_TESTS_OUTCOME{Test Outcome?}
    CHECK_STORY_CRITERIA[[Check Story Criteria Verified]]
    CHECK_FIX_PROGRESS[[Check Fix-Loop Progress]]
    TESTS_INFRA_HALT((⚡))
    UNKNOWN_TESTS_OUTCOME((⚡))
    VERIFY_PASS_END(( ))
    GATE_FIX_PROGRESSING{Fix Loop Progressing?}
    GATE_CHARACTERIZE{Characterizing?}
    HAND_NO_PROGRESS_TO_HUMAN["Hand the Stalled Fix Loop to a Person — see § hand-to-human<br/>decision = the fixer's last pass left the test failure unchanged. Read the failure: is the test or the system side wrong? Fix it by hand or say how, then remove the label.<br/>gate = Verify tests pass (the fix loop made no progress)"]
    FIX_UNEXPECTED_FAILING_TESTS[Fix Unexpected Test Failures — see § fix-unexpected-failing-tests]
    FIX_CHARACTERIZATION_FAILING_TESTS[Fix Failing Characterization Tests]
    FIX_LOOP_NO_PROGRESS_EXHAUSTED((⚡))
    GATE_FIX_FLOW_APPROVED{Fixer Dispatch Approved?}
    FIX_FLOW_NOT_APPROVED((⚡))
    RESOLVE_FIX_SYSTEM_START[[Resolve System Start After the Fix]]
    GATE_FIX_SYSTEM_START{Fix Changed the System?}
    START_SYSTEM_AFTER_FIX[Start the System — see § start-system]
    RESTART_SYSTEM_AFTER_FIX[Restart the System — see § start-system-restart]
    UNKNOWN_FIX_SYSTEM_START((⚡))
    FIX_LOOP_EXHAUSTED((⚡))
    HAND_FAILING_FIX_TO_HUMAN["Hand the Ticket to a Person — see § hand-to-human<br/>decision = the tests expected to pass still fail after the fixer's retry. Is the system code or the test wrong, or is the criterion wrong? Fix it by hand or say how, then remove the label.<br/>gate = Verify tests pass (the fixer's retry)"]
    HAND_FIX_LOOP_TO_HUMAN["Hand the Ticket to a Person — see § hand-to-human<br/>decision = the tests expected to pass still fail after the fixer's retry. Is the test wrong (fix it to match the system), is the criterion wrong, or is the system's behaviour not testable this way? Fix the test side by hand, or say what the test must check, then remove the label.<br/>gate = Verify tests pass (the characterization fixer's retry)"]

    RUN_TESTS --> GATE_TESTS_OUTCOME
    GATE_TESTS_OUTCOME -- Pass --> CHECK_STORY_CRITERIA
    CHECK_STORY_CRITERIA --> VERIFY_PASS_END
    GATE_TESTS_OUTCOME -- Fail --> CHECK_FIX_PROGRESS
    GATE_TESTS_OUTCOME -- Infra --> TESTS_INFRA_HALT
    GATE_TESTS_OUTCOME --> UNKNOWN_TESTS_OUTCOME
    CHECK_FIX_PROGRESS --> GATE_FIX_PROGRESSING
    GATE_FIX_PROGRESSING -- Yes --> GATE_CHARACTERIZE
    GATE_FIX_PROGRESSING -- No --> HAND_NO_PROGRESS_TO_HUMAN
    HAND_NO_PROGRESS_TO_HUMAN --> FIX_LOOP_NO_PROGRESS_EXHAUSTED
    HAND_FIX_LOOP_TO_HUMAN --> FIX_LOOP_EXHAUSTED
    HAND_FAILING_FIX_TO_HUMAN --> FIX_LOOP_EXHAUSTED
    GATE_CHARACTERIZE -- No --> FIX_UNEXPECTED_FAILING_TESTS
    GATE_CHARACTERIZE -- Yes --> FIX_CHARACTERIZATION_FAILING_TESTS
    FIX_UNEXPECTED_FAILING_TESTS --> GATE_FIX_FLOW_APPROVED
    FIX_CHARACTERIZATION_FAILING_TESTS --> GATE_FIX_FLOW_APPROVED
    GATE_FIX_FLOW_APPROVED -- Rejected --> FIX_FLOW_NOT_APPROVED
    GATE_FIX_FLOW_APPROVED --> RESOLVE_FIX_SYSTEM_START
    RESOLVE_FIX_SYSTEM_START --> GATE_FIX_SYSTEM_START
    GATE_FIX_SYSTEM_START -- None --> RUN_TESTS
    GATE_FIX_SYSTEM_START -- Start --> START_SYSTEM_AFTER_FIX
    GATE_FIX_SYSTEM_START -- Restart --> RESTART_SYSTEM_AFTER_FIX
    GATE_FIX_SYSTEM_START --> UNKNOWN_FIX_SYSTEM_START
    START_SYSTEM_AFTER_FIX --> RUN_TESTS
    RESTART_SYSTEM_AFTER_FIX --> RUN_TESTS

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_FIX_PROGRESS,CHECK_STORY_CRITERIA,RESOLVE_FIX_SYSTEM_START serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class FIX_FLOW_NOT_APPROVED,FIX_LOOP_EXHAUSTED,FIX_LOOP_NO_PROGRESS_EXHAUSTED,TESTS_INFRA_HALT,UNKNOWN_FIX_SYSTEM_START,UNKNOWN_TESTS_OUTCOME errorEndNode
```

## Verify Tests Fail

```mermaid
flowchart TD
    RUN_TESTS[Run Tests]
    GATE_TESTS_OUTCOME{Test Outcome?}
    GATE_CHARACTERIZE{Characterizing?}
    CHECK_STORY_CRITERIA[[Check Story Criteria Not Passing]]
    TESTS_INFRA_HALT((⚡))
    UNKNOWN_TESTS_OUTCOME((⚡))
    FIX_UNEXPECTED_PASSING_TESTS[Fix Unexpectedly Passing Tests — see § fix-unexpected-passing-tests]
    FIX_CHARACTERIZATION_PASSING_TESTS[Fix Passing Characterization Tests]
    VERIFY_FAIL_END(( ))
    GATE_FIX_FLOW_APPROVED{Fixer Dispatch Approved?}
    FIX_FLOW_NOT_APPROVED((⚡))
    FIX_LOOP_EXHAUSTED((⚡))
    HAND_FIX_LOOP_TO_HUMAN["Hand the Ticket to a Person — see § hand-to-human<br/>decision = the tests expected to fail still pass after the fixer's retry. Does the test reach its assertion on the right path? Tighten it by hand, or confirm the pass is right, then remove the label.<br/>gate = Verify tests fail (the characterization fixer's retry)"]
    HAND_PASSING_FIX_TO_HUMAN["Hand the Ticket to a Person — see § hand-to-human<br/>decision = the tests expected to fail still pass after the fixer's retry. Does the test reach its assertion on the right path, or does the system already do what the story asks? Tighten the test by hand or confirm the pass is right, then remove the label.<br/>gate = Verify tests fail (the fixer's retry)"]

    RUN_TESTS --> GATE_TESTS_OUTCOME
    GATE_TESTS_OUTCOME -- Pass --> GATE_CHARACTERIZE
    GATE_TESTS_OUTCOME -- Fail --> CHECK_STORY_CRITERIA
    CHECK_STORY_CRITERIA --> VERIFY_FAIL_END
    GATE_TESTS_OUTCOME -- Infra --> TESTS_INFRA_HALT
    GATE_TESTS_OUTCOME --> UNKNOWN_TESTS_OUTCOME
    GATE_CHARACTERIZE -- No --> FIX_UNEXPECTED_PASSING_TESTS
    GATE_CHARACTERIZE -- Yes --> FIX_CHARACTERIZATION_PASSING_TESTS
    HAND_FIX_LOOP_TO_HUMAN --> FIX_LOOP_EXHAUSTED
    HAND_PASSING_FIX_TO_HUMAN --> FIX_LOOP_EXHAUSTED
    FIX_UNEXPECTED_PASSING_TESTS --> GATE_FIX_FLOW_APPROVED
    FIX_CHARACTERIZATION_PASSING_TESTS --> GATE_FIX_FLOW_APPROVED
    GATE_FIX_FLOW_APPROVED -- Rejected --> FIX_FLOW_NOT_APPROVED
    GATE_FIX_FLOW_APPROVED --> RUN_TESTS

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_STORY_CRITERIA serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class FIX_FLOW_NOT_APPROVED,FIX_LOOP_EXHAUSTED,TESTS_INFRA_HALT,UNKNOWN_TESTS_OUTCOME errorEndNode
```

## Write Acceptance Tests

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = acceptance-test-writer<br/>approver-role = QA and/or Developers<br/>category = test-agent<br/>reviewer = <br/>task-name = write-acceptance-tests"]
    WAT_END(( ))

    EXECUTE_AGENT --> WAT_END
    WRITE-ACCEPTANCE-TESTS_OUTPUTS[/"dsl-port-changed: bool<br/>test-names?: string-list<br/>scope-exception-files?: string-list<br/>scope-exception-reason?: string"/]
    WAT_END -. produces .-> WRITE-ACCEPTANCE-TESTS_OUTPUTS

    classDef outputNode fill:#e7f0ff,stroke:#004085,stroke-width:1px,stroke-dasharray:4 2,color:#000000
    class WRITE-ACCEPTANCE-TESTS_OUTPUTS outputNode
```

## Write External System Contract Tests

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = contract-test-writer<br/>category = test-agent<br/>task-name = write-contract-tests"]
    WCT_END(( ))

    EXECUTE_AGENT --> WCT_END
    WRITE-CONTRACT-TESTS_OUTPUTS[/"dsl-port-changed: bool<br/>test-names?: string-list<br/>scope-exception-files?: string-list<br/>scope-exception-reason?: string"/]
    WCT_END -. produces .-> WRITE-CONTRACT-TESTS_OUTPUTS

    classDef outputNode fill:#e7f0ff,stroke:#004085,stroke-width:1px,stroke-dasharray:4 2,color:#000000
    class WRITE-CONTRACT-TESTS_OUTPUTS outputNode
```

## Implement DSL

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = dsl-implementer<br/>approver-role = Developers<br/>category = system-agent<br/>reviewer = <br/>task-name = implement-dsl"]
    IMPL_DSL_END(( ))

    EXECUTE_AGENT --> IMPL_DSL_END
    IMPLEMENT-DSL_OUTPUTS[/"system-driver-port-changed: bool<br/>external-driver-port-changed: bool<br/>scope-exception-files?: string-list<br/>scope-exception-reason?: string"/]
    IMPL_DSL_END -. produces .-> IMPLEMENT-DSL_OUTPUTS

    classDef outputNode fill:#e7f0ff,stroke:#004085,stroke-width:1px,stroke-dasharray:4 2,color:#000000
    class IMPLEMENT-DSL_OUTPUTS outputNode
```

## Implement System

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = system-implementer<br/>category = system-agent<br/>task-name = implement-system"]
    IMPL_SYS_END(( ))

    EXECUTE_AGENT --> IMPL_SYS_END
```

## Implement System Driver Adapters

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = system-driver-adapter-implementer<br/>approver-role = Developers<br/>category = system-agent<br/>reviewer = <br/>task-name = implement-system-driver-adapters"]
    IMPL_SYS_DA_END(( ))

    EXECUTE_AGENT --> IMPL_SYS_DA_END
```

## Implement External System Driver Adapters

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = external-system-driver-adapter-implementer<br/>category = system-agent<br/>task-name = implement-external-system-driver-adapters"]
    IMPL_EXT_DA_END(( ))

    EXECUTE_AGENT --> IMPL_EXT_DA_END
```

## Implement External System Stubs

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = external-system-stub-implementer<br/>category = system-agent<br/>task-name = implement-external-system-stubs"]
    IMPL_STUBS_END(( ))

    EXECUTE_AGENT --> IMPL_STUBS_END
```

## Fix Unexpected Passing Tests

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = unexpected-passing-tests-fixer<br/>category = human<br/>task-name = fix-unexpected-passing-tests"]
    FIX_PASS_END(( ))

    EXECUTE_AGENT --> FIX_PASS_END
```

## Fix Unexpected Failing Tests

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = unexpected-failing-tests-fixer<br/>category = human<br/>task-name = fix-unexpected-failing-tests"]
    FIX_FAIL_END(( ))

    EXECUTE_AGENT --> FIX_FAIL_END
```

## Refactor Tests

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = test-refactorer<br/>category = test-agent<br/>task-name = refactor-tests"]
    REFACTOR_TESTS_END(( ))

    EXECUTE_AGENT --> REFACTOR_TESTS_END
```

## Refactor System

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = system-refactorer<br/>category = system-agent<br/>task-name = refactor-system"]
    REFACTOR_SYS_END(( ))

    EXECUTE_AGENT --> REFACTOR_SYS_END
```

## Find Open Questions

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = acceptance-criteria-preparer<br/>category = test-agent<br/>return-on-post-rejection = true<br/>task-name = find-open-questions"]
    FIND_OPEN_QUESTIONS_END(( ))

    EXECUTE_AGENT --> FIND_OPEN_QUESTIONS_END
    FIND-OPEN-QUESTIONS_OUTPUTS[/"product-today: string<br/>story-changes: string<br/>conflicts?: string<br/>open-questions?: string<br/>use-case?: string<br/>use-case-why?: string<br/>related-stories?: string<br/>design-boundaries?: string"/]
    FIND_OPEN_QUESTIONS_END -. produces .-> FIND-OPEN-QUESTIONS_OUTPUTS

    classDef outputNode fill:#e7f0ff,stroke:#004085,stroke-width:1px,stroke-dasharray:4 2,color:#000000
    class FIND-OPEN-QUESTIONS_OUTPUTS outputNode
```

## Hold Business Needs Discovery

```mermaid
flowchart TD
    EXECUTE_AGENT["Open the Session — see § execute-agent<br/>agent = discover-business-needs<br/>category = human<br/>return-on-post-rejection = true<br/>task-name = hold-business-needs-discovery"]
    HOLD_BUSINESS_NEEDS_DISCOVERY_END(( ))

    EXECUTE_AGENT --> HOLD_BUSINESS_NEEDS_DISCOVERY_END
```

## Draft Acceptance Criteria

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = acceptance-criteria-writer<br/>category = test-agent<br/>return-on-post-rejection = true<br/>task-name = draft-acceptance-criteria"]
    DRAFT_ACCEPTANCE_CRITERIA_END(( ))

    EXECUTE_AGENT --> DRAFT_ACCEPTANCE_CRITERIA_END
    DRAFT-ACCEPTANCE-CRITERIA_OUTPUTS[/has-ui: bool/]
    DRAFT_ACCEPTANCE_CRITERIA_END -. produces .-> DRAFT-ACCEPTANCE-CRITERIA_OUTPUTS

    classDef outputNode fill:#e7f0ff,stroke:#004085,stroke-width:1px,stroke-dasharray:4 2,color:#000000
    class DRAFT-ACCEPTANCE-CRITERIA_OUTPUTS outputNode
```

## Hold Acceptance Criteria Review

```mermaid
flowchart TD
    EXECUTE_AGENT["Open the Session — see § execute-agent<br/>agent = review-acceptance-criteria<br/>category = human<br/>return-on-post-rejection = true<br/>task-name = hold-acceptance-criteria-review"]
    HOLD_ACCEPTANCE_CRITERIA_REVIEW_END(( ))

    EXECUTE_AGENT --> HOLD_ACCEPTANCE_CRITERIA_REVIEW_END
```

## Compile Tests

```mermaid
flowchart TD
    EXECUTE_COMMAND["Dispatch the Command — see § execute-command<br/>category = command<br/>command = gh optivem system-test compile<br/>task-name = compile-tests"]
    COMPILE_TESTS_END(( ))

    EXECUTE_COMMAND --> COMPILE_TESTS_END
```

## Build System

```mermaid
flowchart TD
    EXECUTE_COMMAND["Dispatch the Command — see § execute-command<br/>category = command<br/>command = gh optivem system build<br/>task-name = build-system"]
    BUILD_SYS_END(( ))

    EXECUTE_COMMAND --> BUILD_SYS_END
```

## Start System

```mermaid
flowchart TD
    EXECUTE_COMMAND["Dispatch the Command — see § execute-command<br/>category = command<br/>command = gh optivem system start<br/>task-name = start-system"]
    START_SYS_END(( ))

    EXECUTE_COMMAND --> START_SYS_END
```

## Commit

```mermaid
flowchart TD
    EXECUTE_COMMAND["Dispatch the Command — see § execute-command<br/>command = gh optivem commit --yes --all --include-untracked --allow-detached<br/>task-name = commit"]
    COMMIT_MID_END(( ))

    EXECUTE_COMMAND --> COMMIT_MID_END
```

## Run Tests

```mermaid
flowchart TD
    EXECUTE_COMMAND["Dispatch the Command — see § execute-command<br/>category = command<br/>command = gh optivem system-test run<br/>fix-on-failure = false<br/>task-name = run-tests"]
    RUN_TESTS_END(( ))

    EXECUTE_COMMAND --> RUN_TESTS_END
```

## Approve

```mermaid
flowchart TD
    ASK_HUMAN["${question}"]
    GATE_APPROVED{Approval Outcome?}
    APPROVE_OK_END(( ))
    APPROVE_REJECT_END(( ))

    ASK_HUMAN --> GATE_APPROVED
    GATE_APPROVED -- Approved --> APPROVE_OK_END
    GATE_APPROVED -- Rejected --> APPROVE_REJECT_END

    classDef humanNode fill:#ffeb3b,stroke:#fbc02d,stroke-width:2px,color:#000000
    class ASK_HUMAN humanNode
```

## Execute Agent

```mermaid
flowchart TD
    APPROVE_PRE[Request Approval — see § approve]
    GATE_APPROVED_PRE{Approval Outcome?}
    SNAPSHOT_WORKING_TREE[["Snapshot working tree (per-phase baseline)"]]
    EXECUTE_AGENT_REJECTED_END(( ))
    RUN_AGENT["Run agent ${agent} (task: ${task-name})"]
    VALIDATE_OUTPUTS_AND_SCOPES[["Validate outputs & scopes"]]
    GATE_SCOPE_EXCEPTION_REQUESTED{Scope Exception Requested?}
    CATEGORIZE_SCOPE_EXCEPTION[[Categorize Scope Exception]]
    GATE_OUTPUTS_AND_SCOPES_VALID{Outputs and Scopes Valid?}
    GATE_SCOPE_EXCEPTION_NEEDS_ESCC{Scope Exception Kind?}
    GATE_REVIEWER_CONFIGURED{Reviewer Configured?}
    GATE_FIX_ON_FAILURE{Fix on Failure Enabled?}
    ESCC_UNDECLARED_HALT((⚡))
    CONTRADICTORY_TESTS_HALT((⚡))
    STOP_SCOPE_VIOLATION((⚡))
    RUN_REVIEWER["Review the Agent Output — see § ${reviewer}"]
    APPROVE_POST[Confirm Approval — see § approve]
    FIX[Fix the Failure — see § fix]
    GATE_REVIEW_FINDINGS{Blocking Review Findings?}
    GATE_APPROVED_POST{Approval Outcome?}
    REQUEST_REVISION[[Send Blocking Findings to the Agent]]
    SUMMARIZE_REVIEW[[Summarize Review Findings]]
    EXECUTE_AGENT_END(( ))
    GATE_RETURN_ON_POST_REJECTION{Caller Handles Rejection?}
    APPROVE_POST_REVIEWED["Confirm Approval (Reviewed) — see § approve"]
    EXECUTE_AGENT_OUTPUT_DECLINED_END(( ))
    EXECUTE_AGENT_OUTPUT_REJECTED_END((⚡))
    AGENT_FIX_EXHAUSTED((⚡))
    HAND_AGENT_FIX_TO_HUMAN["Hand the Ticket to a Person — see § hand-to-human<br/>decision = the agent's output is still invalid (outputs or write scope) after the fixer's retry. Widen the scope, or do the step by hand, then remove the label.<br/>gate = Agent output check (the fixer's retry)"]

    APPROVE_PRE --> GATE_APPROVED_PRE
    GATE_APPROVED_PRE -- Approved --> SNAPSHOT_WORKING_TREE
    GATE_APPROVED_PRE -- Rejected --> EXECUTE_AGENT_REJECTED_END
    SNAPSHOT_WORKING_TREE --> RUN_AGENT
    RUN_AGENT --> VALIDATE_OUTPUTS_AND_SCOPES
    VALIDATE_OUTPUTS_AND_SCOPES --> GATE_SCOPE_EXCEPTION_REQUESTED
    GATE_SCOPE_EXCEPTION_REQUESTED -- Yes --> CATEGORIZE_SCOPE_EXCEPTION
    GATE_SCOPE_EXCEPTION_REQUESTED -- No --> GATE_OUTPUTS_AND_SCOPES_VALID
    CATEGORIZE_SCOPE_EXCEPTION --> GATE_SCOPE_EXCEPTION_NEEDS_ESCC
    GATE_SCOPE_EXCEPTION_NEEDS_ESCC -- Escc Undeclared --> ESCC_UNDECLARED_HALT
    GATE_SCOPE_EXCEPTION_NEEDS_ESCC -- Contradictory Tests --> CONTRADICTORY_TESTS_HALT
    GATE_SCOPE_EXCEPTION_NEEDS_ESCC -- Other --> STOP_SCOPE_VIOLATION
    GATE_OUTPUTS_AND_SCOPES_VALID -- Yes --> GATE_REVIEWER_CONFIGURED
    GATE_OUTPUTS_AND_SCOPES_VALID -- No --> GATE_FIX_ON_FAILURE
    GATE_FIX_ON_FAILURE -- Yes --> FIX
    GATE_FIX_ON_FAILURE -- No --> APPROVE_POST
    FIX --> RUN_AGENT
    HAND_AGENT_FIX_TO_HUMAN --> AGENT_FIX_EXHAUSTED
    GATE_REVIEWER_CONFIGURED -- Yes --> RUN_REVIEWER
    GATE_REVIEWER_CONFIGURED -- No --> APPROVE_POST
    RUN_REVIEWER --> GATE_REVIEW_FINDINGS
    GATE_REVIEW_FINDINGS -- Yes --> REQUEST_REVISION
    GATE_REVIEW_FINDINGS -- No --> SUMMARIZE_REVIEW
    REQUEST_REVISION --> RUN_AGENT
    SUMMARIZE_REVIEW --> APPROVE_POST_REVIEWED
    APPROVE_POST --> GATE_APPROVED_POST
    APPROVE_POST_REVIEWED --> GATE_APPROVED_POST
    GATE_APPROVED_POST -- Approved --> EXECUTE_AGENT_END
    GATE_APPROVED_POST -- Rejected --> GATE_RETURN_ON_POST_REJECTION
    GATE_RETURN_ON_POST_REJECTION -- Yes --> EXECUTE_AGENT_OUTPUT_DECLINED_END
    GATE_RETURN_ON_POST_REJECTION -- No --> EXECUTE_AGENT_OUTPUT_REJECTED_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CATEGORIZE_SCOPE_EXCEPTION,REQUEST_REVISION,SNAPSHOT_WORKING_TREE,SUMMARIZE_REVIEW,VALIDATE_OUTPUTS_AND_SCOPES serviceNode

    classDef agentNode fill:#004085,stroke:#002752,stroke-width:2px,color:#ffffff
    class RUN_AGENT agentNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class AGENT_FIX_EXHAUSTED,CONTRADICTORY_TESTS_HALT,ESCC_UNDECLARED_HALT,EXECUTE_AGENT_OUTPUT_REJECTED_END,STOP_SCOPE_VIOLATION errorEndNode
```

## Execute Command

```mermaid
flowchart TD
    APPROVE_PRE[Request Approval — see § approve]
    GATE_APPROVED_PRE{Approval Outcome?}
    RUN_COMMAND[["Run command ${command}"]]
    EXECUTE_COMMAND_REJECTED_END(( ))
    GATE_COMMAND_SUCCEEDED{Command Succeeded?}
    EXECUTE_COMMAND_END(( ))
    GATE_FIX_ON_FAILURE{Fix on Failure Enabled?}
    FIX[Fix the Failure — see § fix]
    COMMAND_FIX_EXHAUSTED((⚡))
    HAND_COMMAND_FIX_TO_HUMAN["Hand the Ticket to a Person — see § hand-to-human<br/>decision = the command still fails after the fixer's retry (likely outside the fixer's scope: build setup, dependencies, the environment). Fix the cause by hand, then remove the label.<br/>gate = Command (the fixer's retry)"]

    APPROVE_PRE --> GATE_APPROVED_PRE
    GATE_APPROVED_PRE -- Approved --> RUN_COMMAND
    GATE_APPROVED_PRE -- Rejected --> EXECUTE_COMMAND_REJECTED_END
    RUN_COMMAND --> GATE_COMMAND_SUCCEEDED
    GATE_COMMAND_SUCCEEDED -- Yes --> EXECUTE_COMMAND_END
    GATE_COMMAND_SUCCEEDED -- No --> GATE_FIX_ON_FAILURE
    GATE_FIX_ON_FAILURE -- Yes --> FIX
    GATE_FIX_ON_FAILURE -- No --> EXECUTE_COMMAND_END
    FIX --> RUN_COMMAND
    HAND_COMMAND_FIX_TO_HUMAN --> COMMAND_FIX_EXHAUSTED

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class RUN_COMMAND serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class COMMAND_FIX_EXHAUSTED errorEndNode
```

## Fix

```mermaid
flowchart TD
    APPROVE_PRE["Request Approval — see § approve<br/>category = human"]
    GATE_APPROVED_PRE{Approval Outcome?}
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>category = human<br/>fix-on-failure = false<br/>return-on-post-rejection = false<br/>reviewer = "]
    FIX_REJECTED_END((⚡))
    FIX_END(( ))

    APPROVE_PRE --> GATE_APPROVED_PRE
    GATE_APPROVED_PRE -- Approved --> EXECUTE_AGENT
    GATE_APPROVED_PRE -- Rejected --> FIX_REJECTED_END
    EXECUTE_AGENT --> FIX_END

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class FIX_REJECTED_END errorEndNode
```

## Characterize Acceptance Tests

```mermaid
flowchart TD
    WRITE_LEGACY_ACCEPTANCE_TESTS[Write the Acceptance Tests, DSL and Drivers — see § write-legacy-acceptance-tests]
    COMPILE_TESTS[Compile Tests]
    START_SYSTEM["Start System<br/>system-suite = acceptance"]
    VERIFY_TESTS_PASS_ACCEPTANCE["Verify Acceptance Tests Pass — see § verify-tests-pass<br/>suite = acceptance"]
    CHECK_WEAK_ASSERTIONS[[Check New Tests Assert an Outcome]]
    GATE_WEAK_ASSERTIONS_OK{New Tests Assert an Outcome?}
    CHECK_TESTS_LIVE[[Check New Tests Fail With Their Expectation Flipped]]
    FIX_WEAK_ASSERTIONS[Strengthen the Weak Assertions — see § fix-weak-assertions]
    GATE_TESTS_LIVE{New Tests Fail With Their Expectation Flipped?}
    COMMIT_ACCEPTANCE_TESTS["Commit Acceptance Tests, DSL and Drivers — see § commit<br/>category = test-commit"]
    FIX_TESTS_NOT_LIVE[Make the Tests Assert What the System Produces — see § fix-tests-not-live]
    VALIDATE_CHANNELS_REGISTERED[[Validate Touched Channels Are Configured]]
    CHARACTERIZE_ACCEPTANCE_TESTS_END(( ))
    HAND_TESTS_NOT_LIVE_TO_HUMAN["Hand the Ticket to a Person — see § hand-to-human<br/>decision = the listed tests still pass with their expected value flipped after the fixer's retry, so they do not observe the system's outcome. Make each assertion check the value the system produces, or say what it must check, then remove the label.<br/>gate = Check new tests fail with their expectation flipped (the fixer's retry)"]
    HAND_WEAK_ASSERTIONS_TO_HUMAN["Hand the Ticket to a Person — see § hand-to-human<br/>decision = the listed tests still assert no outcome (or only success / no error) after the fixer's retry. Strengthen each assertion to pin the outcome the system produces today, or say what it must check, then remove the label.<br/>gate = Check new tests assert an outcome (the fixer's retry)"]
    TESTS_NOT_LIVE_EXHAUSTED((⚡))
    WEAK_ASSERTIONS_EXHAUSTED((⚡))

    WRITE_LEGACY_ACCEPTANCE_TESTS --> COMPILE_TESTS
    COMPILE_TESTS --> START_SYSTEM
    START_SYSTEM --> VERIFY_TESTS_PASS_ACCEPTANCE
    VERIFY_TESTS_PASS_ACCEPTANCE --> CHECK_WEAK_ASSERTIONS
    CHECK_WEAK_ASSERTIONS --> GATE_WEAK_ASSERTIONS_OK
    GATE_WEAK_ASSERTIONS_OK -- Yes --> CHECK_TESTS_LIVE
    GATE_WEAK_ASSERTIONS_OK -- No --> FIX_WEAK_ASSERTIONS
    FIX_WEAK_ASSERTIONS --> VERIFY_TESTS_PASS_ACCEPTANCE
    HAND_WEAK_ASSERTIONS_TO_HUMAN --> WEAK_ASSERTIONS_EXHAUSTED
    CHECK_TESTS_LIVE --> GATE_TESTS_LIVE
    GATE_TESTS_LIVE -- Yes --> COMMIT_ACCEPTANCE_TESTS
    GATE_TESTS_LIVE -- No --> FIX_TESTS_NOT_LIVE
    FIX_TESTS_NOT_LIVE --> VERIFY_TESTS_PASS_ACCEPTANCE
    HAND_TESTS_NOT_LIVE_TO_HUMAN --> TESTS_NOT_LIVE_EXHAUSTED
    COMMIT_ACCEPTANCE_TESTS --> VALIDATE_CHANNELS_REGISTERED
    VALIDATE_CHANNELS_REGISTERED --> CHARACTERIZE_ACCEPTANCE_TESTS_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_TESTS_LIVE,CHECK_WEAK_ASSERTIONS,VALIDATE_CHANNELS_REGISTERED serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class TESTS_NOT_LIVE_EXHAUSTED,WEAK_ASSERTIONS_EXHAUSTED errorEndNode
```

## Characterize and Review Use Case Tests

```mermaid
flowchart TD
    START_REVIEW_BRANCH[[Work on the Tests' Review Branch]]
    CHARACTERIZE_TEST_LAYERS[Characterize the Test Layers — see § characterize-test-layers]
    FILE_SUSPICIOUS_BEHAVIOUR[[Hand Suspicious Behaviour to a Person]]
    DELETE_USE_CASE_CRITERIA[[Delete This Use Case's Criteria]]
    COMMIT_CRITERIA_DELETION["Commit Criteria Deletion — see § commit<br/>category = test-commit"]
    OPEN_TESTS_PR[Open the Tests PR and Wait for Its Merge — see § review-pr]
    CHARACTERIZE_AND_REVIEW_USE_CASE_TESTS_END(( ))

    START_REVIEW_BRANCH --> CHARACTERIZE_TEST_LAYERS
    CHARACTERIZE_TEST_LAYERS --> FILE_SUSPICIOUS_BEHAVIOUR
    FILE_SUSPICIOUS_BEHAVIOUR --> DELETE_USE_CASE_CRITERIA
    DELETE_USE_CASE_CRITERIA --> COMMIT_CRITERIA_DELETION
    COMMIT_CRITERIA_DELETION --> OPEN_TESTS_PR
    OPEN_TESTS_PR --> CHARACTERIZE_AND_REVIEW_USE_CASE_TESTS_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class DELETE_USE_CASE_CRITERIA,FILE_SUSPICIOUS_BEHAVIOUR,START_REVIEW_BRANCH serviceNode
```

## Characterize Test Layers

```mermaid
flowchart TD
    RESTAMP_BEFORE_EXTERNAL[[Re-stamp the Use Case]]
    EXTERNAL_LAYER[External Layer — see § implement-external-drivers-if-needed]
    COMMIT_EXTERNAL_SYSTEMS["Commit External Systems — see § commit<br/>category = test-commit"]
    SAFETY_GATE_EXTERNAL[Safety Gate — see § verify-system-unchanged]
    RESTAMP_BEFORE_ACCEPTANCE_TESTS[[Re-stamp the Use Case]]
    ACCEPTANCE_TEST_LAYER["Acceptance Tests, DSL and Drivers — see § characterize-acceptance-tests<br/>task-name = write-legacy-acceptance-tests"]
    SAFETY_GATE_ACCEPTANCE_TESTS[Safety Gate — see § verify-system-unchanged]
    RESTAMP_AFTER_TEST_LAYERS[[Re-stamp the Use Case's Tests]]
    CHARACTERIZE_TEST_LAYERS_END(( ))

    RESTAMP_BEFORE_EXTERNAL --> EXTERNAL_LAYER
    EXTERNAL_LAYER --> COMMIT_EXTERNAL_SYSTEMS
    COMMIT_EXTERNAL_SYSTEMS --> SAFETY_GATE_EXTERNAL
    SAFETY_GATE_EXTERNAL --> RESTAMP_BEFORE_ACCEPTANCE_TESTS
    RESTAMP_BEFORE_ACCEPTANCE_TESTS --> ACCEPTANCE_TEST_LAYER
    ACCEPTANCE_TEST_LAYER --> SAFETY_GATE_ACCEPTANCE_TESTS
    SAFETY_GATE_ACCEPTANCE_TESTS --> RESTAMP_AFTER_TEST_LAYERS
    RESTAMP_AFTER_TEST_LAYERS --> CHARACTERIZE_TEST_LAYERS_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class RESTAMP_AFTER_TEST_LAYERS,RESTAMP_BEFORE_ACCEPTANCE_TESTS,RESTAMP_BEFORE_EXTERNAL serviceNode
```

## Characterize Use Case

```mermaid
flowchart TD
    OPEN_USE_CASE_TICKET[["Open the Use Case's Ticket (or Reuse It)"]]
    USE_CASE_SPEC[Write the Use Case Spec and Have It Reviewed in a PR — see § write-and-review-legacy-use-case-spec]
    USE_CASE_TESTS[Characterize the Use Case's Tests and Have Them Reviewed in a PR — see § characterize-and-review-use-case-tests]
    CHARACTERIZE_USE_CASE_END(( ))

    OPEN_USE_CASE_TICKET --> USE_CASE_SPEC
    USE_CASE_SPEC --> USE_CASE_TESTS
    USE_CASE_TESTS --> CHARACTERIZE_USE_CASE_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class OPEN_USE_CASE_TICKET serviceNode
```

## Claim Story

```mermaid
flowchart TD
    GATE_STORY_CLAIM{Story?}
    MARK_STORY_TESTS_IN_PROGRESS[[Mark TESTS / CODE IN PROGRESS]]
    CLAIM_STORY_END(( ))

    GATE_STORY_CLAIM -- Story --> MARK_STORY_TESTS_IN_PROGRESS
    GATE_STORY_CLAIM --> CLAIM_STORY_END
    MARK_STORY_TESTS_IN_PROGRESS --> CLAIM_STORY_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class MARK_STORY_TESTS_IN_PROGRESS serviceNode
```

## Fix Failing Characterization Tests

```mermaid
flowchart TD
    SNAPSHOT_STAND_INS[[Snapshot the Working Tree for the Stand-in Check]]
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = characterization-test-fixer<br/>category = test-agent<br/>task-name = fix-characterization-failing-tests"]
    CHECK_STAND_INS_CHANGED[[Check Whether the Fixer Changed a Stand-in]]
    GATE_STAND_INS_CHANGED{Stand-ins Changed?}
    RESTART_EXTERNAL_SYSTEMS[Restart External Stand-ins Only — see § restart-external-systems]
    FIX_CHAR_FAIL_END(( ))

    SNAPSHOT_STAND_INS --> EXECUTE_AGENT
    EXECUTE_AGENT --> CHECK_STAND_INS_CHANGED
    CHECK_STAND_INS_CHANGED --> GATE_STAND_INS_CHANGED
    GATE_STAND_INS_CHANGED -- Yes --> RESTART_EXTERNAL_SYSTEMS
    GATE_STAND_INS_CHANGED -- No --> FIX_CHAR_FAIL_END
    RESTART_EXTERNAL_SYSTEMS --> FIX_CHAR_FAIL_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_STAND_INS_CHANGED,SNAPSHOT_STAND_INS serviceNode
```

## Fix Passing Characterization Tests

```mermaid
flowchart TD
    SNAPSHOT_STAND_INS[[Snapshot the Working Tree for the Stand-in Check]]
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = characterization-test-fixer<br/>category = test-agent<br/>task-name = fix-characterization-passing-tests<br/>verify-failure-output = none: the tests passed"]
    CHECK_STAND_INS_CHANGED[[Check Whether the Fixer Changed a Stand-in]]
    GATE_STAND_INS_CHANGED{Stand-ins Changed?}
    RESTART_EXTERNAL_SYSTEMS[Restart External Stand-ins Only — see § restart-external-systems]
    FIX_CHAR_PASS_END(( ))

    SNAPSHOT_STAND_INS --> EXECUTE_AGENT
    EXECUTE_AGENT --> CHECK_STAND_INS_CHANGED
    CHECK_STAND_INS_CHANGED --> GATE_STAND_INS_CHANGED
    GATE_STAND_INS_CHANGED -- Yes --> RESTART_EXTERNAL_SYSTEMS
    GATE_STAND_INS_CHANGED -- No --> FIX_CHAR_PASS_END
    RESTART_EXTERNAL_SYSTEMS --> FIX_CHAR_PASS_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_STAND_INS_CHANGED,SNAPSHOT_STAND_INS serviceNode
```

## Strengthen the Story's Weak Assertions

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = story-test-writer<br/>approver-role = QA and/or Developers<br/>category = test-agent<br/>reviewer = <br/>task-name = fix-story-weak-assertions"]
    FIX_STORY_WEAK_ASSERTIONS_END(( ))

    EXECUTE_AGENT --> FIX_STORY_WEAK_ASSERTIONS_END
    FIX-STORY-WEAK-ASSERTIONS_OUTPUTS[/test-names: string-list/]
    FIX_STORY_WEAK_ASSERTIONS_END -. produces .-> FIX-STORY-WEAK-ASSERTIONS_OUTPUTS

    classDef outputNode fill:#e7f0ff,stroke:#004085,stroke-width:1px,stroke-dasharray:4 2,color:#000000
    class FIX-STORY-WEAK-ASSERTIONS_OUTPUTS outputNode
```

## Make Tests Assert What the System Produces

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = characterization-test-fixer<br/>category = test-agent<br/>task-name = fix-tests-not-live"]
    FIX_TESTS_NOT_LIVE_END(( ))

    EXECUTE_AGENT --> FIX_TESTS_NOT_LIVE_END
```

## Strengthen Weak Assertions

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = characterization-test-fixer<br/>category = test-agent<br/>task-name = fix-weak-assertions"]
    FIX_WEAK_ASSERTIONS_END(( ))

    EXECUTE_AGENT --> FIX_WEAK_ASSERTIONS_END
```

## Hand to Human

```mermaid
flowchart TD
    HAND_TO_HUMAN[[Label the Ticket Human and Say What to Decide]]
    HAND_TO_HUMAN_END(( ))

    HAND_TO_HUMAN --> HAND_TO_HUMAN_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class HAND_TO_HUMAN serviceNode
```

## Implement External System Real Simulator

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = external-system-real-simulator-implementer<br/>category = system-agent<br/>task-name = implement-external-system-real-simulator"]
    IMPL_REAL_SIM_END(( ))

    EXECUTE_AGENT --> IMPL_REAL_SIM_END
```

## Merge Story Into Use Cases

```mermaid
flowchart TD
    CHECK_STORY_MERGE_NEEDED[[Story Needs Merge?]]
    GATE_STORY_MERGE_NEEDED{Merge Needed?}
    MERGE_USE_CASES[Merge Into Use Cases — see § merge-use-cases]
    MERGE_STORY_END(( ))
    VERIFY_STORY_MERGE[[Verify Story Merge]]
    LINK_STORY_CRITERIA[[Link Story to Use Case Criteria]]

    CHECK_STORY_MERGE_NEEDED --> GATE_STORY_MERGE_NEEDED
    GATE_STORY_MERGE_NEEDED -- Yes --> MERGE_USE_CASES
    GATE_STORY_MERGE_NEEDED -- No --> MERGE_STORY_END
    MERGE_USE_CASES --> VERIFY_STORY_MERGE
    VERIFY_STORY_MERGE --> LINK_STORY_CRITERIA
    LINK_STORY_CRITERIA --> MERGE_STORY_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_STORY_MERGE_NEEDED,LINK_STORY_CRITERIA,VERIFY_STORY_MERGE serviceNode
```

## Merge Use Cases

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = use-case-merger<br/>category = test-agent<br/>task-name = merge-use-cases"]
    MERGE_USE_CASES_END(( ))

    EXECUTE_AGENT --> MERGE_USE_CASES_END
    MERGE-USE-CASES_OUTPUTS[/"scenario-map: string-list<br/>contradictions?: string-list"/]
    MERGE_USE_CASES_END -. produces .-> MERGE-USE-CASES_OUTPUTS

    classDef outputNode fill:#e7f0ff,stroke:#004085,stroke-width:1px,stroke-dasharray:4 2,color:#000000
    class MERGE-USE-CASES_OUTPUTS outputNode
```

## Push Story Code

```mermaid
flowchart TD
    GATE_STORY_CODE_PUSH{Story?}
    PUSH_STORY_CODE_TO_TRUNK[[Check the Test Side and Push the Code to Trunk]]
    PUSH_STORY_CODE_END(( ))
    WAIT_FOR_COMMIT_STAGE[[Wait for the Commit Stage of the Pushed Commit]]
    GATE_COMMIT_STAGE_GREEN{Commit Stage Green?}
    MARK_DEVELOPMENT_DONE[[Mark DEVELOPMENT DONE]]
    FIX_COMMIT_STAGE[Fix the Red Commit Stage — see § fix-unexpected-failing-tests]
    RESOLVE_COMMIT_STAGE_FIX_START[[Resolve System Start After the Fix]]
    GATE_COMMIT_STAGE_FIX_START{Fix Changed the System?}
    VERIFY_COMMIT_STAGE_FIX["Verify the Story's Tests Pass — see § verify-tests-pass<br/>suite = acceptance"]
    START_SYSTEM_AFTER_COMMIT_STAGE_FIX[Start the System — see § start-system]
    RESTART_SYSTEM_AFTER_COMMIT_STAGE_FIX[Restart the System — see § start-system-restart]
    UNKNOWN_COMMIT_STAGE_FIX_START((⚡))
    COMMIT_COMMIT_STAGE_FIX["Commit the Commit Stage Fix — see § commit<br/>category = system-commit<br/>layer = COMMIT STAGE FIX"]
    COMMIT_STAGE_FIX_EXHAUSTED((⚡))
    HAND_COMMIT_STAGE_TO_HUMAN["Hand the Ticket to a Person — see § hand-to-human<br/>decision = the story's code is on trunk and its commit stage is still red after the fix. Fix trunk by hand or say how, then set the story to Development Done or back to Tests Approved, and remove the label.<br/>gate = Commit stage of the story's pushed code (the fixer's retry)"]

    GATE_STORY_CODE_PUSH -- Story --> PUSH_STORY_CODE_TO_TRUNK
    GATE_STORY_CODE_PUSH --> PUSH_STORY_CODE_END
    PUSH_STORY_CODE_TO_TRUNK --> WAIT_FOR_COMMIT_STAGE
    WAIT_FOR_COMMIT_STAGE --> GATE_COMMIT_STAGE_GREEN
    GATE_COMMIT_STAGE_GREEN -- Yes --> MARK_DEVELOPMENT_DONE
    GATE_COMMIT_STAGE_GREEN --> FIX_COMMIT_STAGE
    MARK_DEVELOPMENT_DONE --> PUSH_STORY_CODE_END
    FIX_COMMIT_STAGE --> RESOLVE_COMMIT_STAGE_FIX_START
    RESOLVE_COMMIT_STAGE_FIX_START --> GATE_COMMIT_STAGE_FIX_START
    GATE_COMMIT_STAGE_FIX_START -- None --> VERIFY_COMMIT_STAGE_FIX
    GATE_COMMIT_STAGE_FIX_START -- Start --> START_SYSTEM_AFTER_COMMIT_STAGE_FIX
    GATE_COMMIT_STAGE_FIX_START -- Restart --> RESTART_SYSTEM_AFTER_COMMIT_STAGE_FIX
    GATE_COMMIT_STAGE_FIX_START --> UNKNOWN_COMMIT_STAGE_FIX_START
    START_SYSTEM_AFTER_COMMIT_STAGE_FIX --> VERIFY_COMMIT_STAGE_FIX
    RESTART_SYSTEM_AFTER_COMMIT_STAGE_FIX --> VERIFY_COMMIT_STAGE_FIX
    VERIFY_COMMIT_STAGE_FIX --> COMMIT_COMMIT_STAGE_FIX
    COMMIT_COMMIT_STAGE_FIX --> PUSH_STORY_CODE_TO_TRUNK
    HAND_COMMIT_STAGE_TO_HUMAN --> COMMIT_STAGE_FIX_EXHAUSTED

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class MARK_DEVELOPMENT_DONE,PUSH_STORY_CODE_TO_TRUNK,RESOLVE_COMMIT_STAGE_FIX_START,WAIT_FOR_COMMIT_STAGE serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class COMMIT_STAGE_FIX_EXHAUSTED,UNKNOWN_COMMIT_STAGE_FIX_START errorEndNode
```

## Push Story Tests

```mermaid
flowchart TD
    GATE_STORY_TESTS_PUSH{Story?}
    PUSH_STORY_TESTS_TO_TRUNK[[Push the Tests to Trunk and Set ACCEPTANCE TESTS DRAFTED]]
    PUSH_STORY_TESTS_END(( ))

    GATE_STORY_TESTS_PUSH -- Story --> PUSH_STORY_TESTS_TO_TRUNK
    GATE_STORY_TESTS_PUSH --> PUSH_STORY_TESTS_END
    PUSH_STORY_TESTS_TO_TRUNK --> PUSH_STORY_TESTS_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class PUSH_STORY_TESTS_TO_TRUNK serviceNode
```

## Reconcile External Contract Producer

```mermaid
flowchart TD
    REFRESH_AFTER_DRIVER[Refresh External Producer]
    PROBE_CONTRACT_REAL["Probe External System Contract Tests Against the Real System — see § run-tests<br/>suite = contract-real"]
    GATE_CONTRACT_REAL_OUTCOME{Contract-Real Outcome?}
    START_SYSTEM_BEFORE_STUB_PROBE["Start System<br/>system-suite = contract-stub"]
    GATE_CONTRACT_REAL_RED_KIND{Real Kind?}
    TESTS_INFRA_HALT((⚡))
    UNKNOWN_TESTS_OUTCOME((⚡))
    PROBE_CONTRACT_STUB["Probe External System Contract Tests Against the Stub — see § run-tests<br/>suite = contract-stub"]
    IMPLEMENT_EXTERNAL_SYSTEM_REAL_SIMULATOR[Implement External System Real Simulator]
    GATE_CHARACTERIZE{Characterizing?}
    GATE_CONTRACT_STUB_OUTCOME{Contract-Stub Outcome?}
    REFRESH_AFTER_SIMULATOR[Refresh External Producer]
    CONTRACT_REAL_UPSTREAM_GAP_HALT((⚡))
    VERIFY_TESTS_PASS_CONTRACT_REAL_TEST_INSTANCE["Verify External System Contract Tests Pass Against the Test Instance — see § verify-tests-pass<br/>suite = contract-real"]
    GATE_STUB_FIDELITY_PRESENT{Stub-Fidelity Tests Authored?}
    IMPLEMENT_EXTERNAL_SYSTEM_STUBS[Implement External System Stubs]
    VERIFY_TESTS_PASS_CONTRACT_REAL_AFTER_SIMULATOR["Verify External System Contract Tests Pass Against the Real Simulator — see § verify-tests-pass<br/>suite = contract-real"]
    PROBE_CONTRACT_STUB_ISOLATED["Probe Stub-Fidelity Tests Against the Stub — see § run-tests<br/>suite = contract-stub"]
    RECONCILE_PRODUCER_END(( ))
    REFRESH_AFTER_STUBS[Refresh External Producer]
    GATE_CONTRACT_STUB_ISOLATED_OUTCOME{Stub-Fidelity Outcome?}
    VERIFY_TESTS_PASS_CONTRACT_STUB["Verify External System Contract Tests Pass Against the Stub — see § verify-tests-pass<br/>suite = contract-stub"]
    IMPLEMENT_EXTERNAL_SYSTEM_STUBS_ISOLATED[Implement External System Stubs]
    REFRESH_AFTER_STUBS_ISOLATED[Refresh External Producer]
    VERIFY_TESTS_PASS_CONTRACT_STUB_ISOLATED["Verify Stub-Fidelity Tests Pass Against the Stub — see § verify-tests-pass<br/>suite = contract-stub"]

    REFRESH_AFTER_DRIVER --> PROBE_CONTRACT_REAL
    PROBE_CONTRACT_REAL --> GATE_CONTRACT_REAL_OUTCOME
    GATE_CONTRACT_REAL_OUTCOME -- Pass --> START_SYSTEM_BEFORE_STUB_PROBE
    GATE_CONTRACT_REAL_OUTCOME -- Fail --> GATE_CONTRACT_REAL_RED_KIND
    GATE_CONTRACT_REAL_OUTCOME -- Infra --> TESTS_INFRA_HALT
    GATE_CONTRACT_REAL_OUTCOME --> UNKNOWN_TESTS_OUTCOME
    GATE_CONTRACT_REAL_RED_KIND -- Simulator --> IMPLEMENT_EXTERNAL_SYSTEM_REAL_SIMULATOR
    GATE_CONTRACT_REAL_RED_KIND -- Test Instance --> GATE_CHARACTERIZE
    GATE_CHARACTERIZE -- No --> CONTRACT_REAL_UPSTREAM_GAP_HALT
    GATE_CHARACTERIZE -- Yes --> VERIFY_TESTS_PASS_CONTRACT_REAL_TEST_INSTANCE
    VERIFY_TESTS_PASS_CONTRACT_REAL_TEST_INSTANCE --> START_SYSTEM_BEFORE_STUB_PROBE
    IMPLEMENT_EXTERNAL_SYSTEM_REAL_SIMULATOR --> REFRESH_AFTER_SIMULATOR
    REFRESH_AFTER_SIMULATOR --> VERIFY_TESTS_PASS_CONTRACT_REAL_AFTER_SIMULATOR
    VERIFY_TESTS_PASS_CONTRACT_REAL_AFTER_SIMULATOR --> START_SYSTEM_BEFORE_STUB_PROBE
    START_SYSTEM_BEFORE_STUB_PROBE --> PROBE_CONTRACT_STUB
    PROBE_CONTRACT_STUB --> GATE_CONTRACT_STUB_OUTCOME
    GATE_CONTRACT_STUB_OUTCOME -- Pass --> GATE_STUB_FIDELITY_PRESENT
    GATE_CONTRACT_STUB_OUTCOME -- Fail --> IMPLEMENT_EXTERNAL_SYSTEM_STUBS
    GATE_CONTRACT_STUB_OUTCOME -- Infra --> TESTS_INFRA_HALT
    GATE_CONTRACT_STUB_OUTCOME --> UNKNOWN_TESTS_OUTCOME
    IMPLEMENT_EXTERNAL_SYSTEM_STUBS --> REFRESH_AFTER_STUBS
    REFRESH_AFTER_STUBS --> VERIFY_TESTS_PASS_CONTRACT_STUB
    VERIFY_TESTS_PASS_CONTRACT_STUB --> GATE_STUB_FIDELITY_PRESENT
    GATE_STUB_FIDELITY_PRESENT -- Yes --> PROBE_CONTRACT_STUB_ISOLATED
    GATE_STUB_FIDELITY_PRESENT -- No --> RECONCILE_PRODUCER_END
    PROBE_CONTRACT_STUB_ISOLATED --> GATE_CONTRACT_STUB_ISOLATED_OUTCOME
    GATE_CONTRACT_STUB_ISOLATED_OUTCOME -- Pass --> RECONCILE_PRODUCER_END
    GATE_CONTRACT_STUB_ISOLATED_OUTCOME -- Fail --> IMPLEMENT_EXTERNAL_SYSTEM_STUBS_ISOLATED
    GATE_CONTRACT_STUB_ISOLATED_OUTCOME -- Infra --> TESTS_INFRA_HALT
    GATE_CONTRACT_STUB_ISOLATED_OUTCOME --> UNKNOWN_TESTS_OUTCOME
    IMPLEMENT_EXTERNAL_SYSTEM_STUBS_ISOLATED --> REFRESH_AFTER_STUBS_ISOLATED
    REFRESH_AFTER_STUBS_ISOLATED --> VERIFY_TESTS_PASS_CONTRACT_STUB_ISOLATED
    VERIFY_TESTS_PASS_CONTRACT_STUB_ISOLATED --> RECONCILE_PRODUCER_END

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class CONTRACT_REAL_UPSTREAM_GAP_HALT,TESTS_INFRA_HALT,UNKNOWN_TESTS_OUTCOME errorEndNode
```

## Redesign External System (per system)

```mermaid
flowchart TD
    RESOLVE_EXTERNAL_SYSTEM[[Resolve External System]]
    GATE_EXTERNAL_SYSTEM_TOUCHED{External System Touched?}
    UPDATE_EXTERNAL_SYSTEM_DRIVER_ADAPTERS[Update External System Driver Adapters]
    EXTERNAL_SYSTEM_SKIPPED(( ))
    RECONCILE_EXTERNAL_CONTRACT_PRODUCER["Reconcile External Contract Producer<br/>test-names = "]
    REDESIGN_EXTERNAL_PER_SYSTEM_END(( ))

    RESOLVE_EXTERNAL_SYSTEM --> GATE_EXTERNAL_SYSTEM_TOUCHED
    GATE_EXTERNAL_SYSTEM_TOUCHED -- Yes --> UPDATE_EXTERNAL_SYSTEM_DRIVER_ADAPTERS
    GATE_EXTERNAL_SYSTEM_TOUCHED -- No --> EXTERNAL_SYSTEM_SKIPPED
    UPDATE_EXTERNAL_SYSTEM_DRIVER_ADAPTERS --> RECONCILE_EXTERNAL_CONTRACT_PRODUCER
    RECONCILE_EXTERNAL_CONTRACT_PRODUCER --> REDESIGN_EXTERNAL_PER_SYSTEM_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class RESOLVE_EXTERNAL_SYSTEM serviceNode

    classDef tddRedNode stroke:#dc3545,stroke-width:3px
    class UPDATE_EXTERNAL_SYSTEM_DRIVER_ADAPTERS tddRedNode
```

## Redesign External System Structure

```mermaid
flowchart TD
    RECORD_BEHAVIOUR_BASE[[Record Behaviour Base]]
    VALIDATE_REDESIGN_EXTERNAL_REQUIRES_ESCC[[Validate Redesign-External Declares ESCC]]
    VALIDATE_EXTERNAL_SYSTEMS_REGISTERED[[Validate External Systems Registered]]
    REDESIGN_EXTERNAL_SYSTEM[Redesign External System — see § redesign-external-system-per-system]
    IMPLEMENT_AND_VERIFY_SYSTEM["Update System — see § implement-and-verify-system<br/>action = update-system<br/>layer-suffix = <br/>suite = <br/>task-name = update-system<br/>test-names = "]
    CHECK_BEHAVIOUR_UNCHANGED[[Check Acceptance Tests and DSL Interface Unchanged]]
    GATE_BEHAVIOUR_UNCHANGED{Behaviour Unchanged?}
    REDESIGN_EXTERNAL_END(( ))
    BEHAVIOUR_CHANGED_HALT((⚡))

    RECORD_BEHAVIOUR_BASE --> VALIDATE_REDESIGN_EXTERNAL_REQUIRES_ESCC
    VALIDATE_REDESIGN_EXTERNAL_REQUIRES_ESCC --> VALIDATE_EXTERNAL_SYSTEMS_REGISTERED
    VALIDATE_EXTERNAL_SYSTEMS_REGISTERED --> REDESIGN_EXTERNAL_SYSTEM
    REDESIGN_EXTERNAL_SYSTEM --> IMPLEMENT_AND_VERIFY_SYSTEM
    IMPLEMENT_AND_VERIFY_SYSTEM --> CHECK_BEHAVIOUR_UNCHANGED
    CHECK_BEHAVIOUR_UNCHANGED --> GATE_BEHAVIOUR_UNCHANGED
    GATE_BEHAVIOUR_UNCHANGED -- Yes --> REDESIGN_EXTERNAL_END
    GATE_BEHAVIOUR_UNCHANGED -- No --> BEHAVIOUR_CHANGED_HALT

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_BEHAVIOUR_UNCHANGED,RECORD_BEHAVIOUR_BASE,VALIDATE_EXTERNAL_SYSTEMS_REGISTERED,VALIDATE_REDESIGN_EXTERNAL_REQUIRES_ESCC serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class BEHAVIOUR_CHANGED_HALT errorEndNode

    classDef tddRedNode stroke:#dc3545,stroke-width:3px
    class REDESIGN_EXTERNAL_SYSTEM tddRedNode

    classDef tddGreenNode stroke:#28a745,stroke-width:3px
    class IMPLEMENT_AND_VERIFY_SYSTEM tddGreenNode
```

## Refresh External Producer

```mermaid
flowchart TD
    GATE_CHARACTERIZE{Characterizing?}
    BUILD_SYSTEM[Build System]
    RESTART_EXTERNAL_SYSTEMS[Restart External Stand-ins Only — see § restart-external-systems]
    START_SYSTEM[Start System — see § start-system-restart]
    REFRESH_EXTERNAL_PRODUCER_END(( ))

    GATE_CHARACTERIZE -- No --> BUILD_SYSTEM
    GATE_CHARACTERIZE -- Yes --> RESTART_EXTERNAL_SYSTEMS
    BUILD_SYSTEM --> START_SYSTEM
    START_SYSTEM --> REFRESH_EXTERNAL_PRODUCER_END
    RESTART_EXTERNAL_SYSTEMS --> REFRESH_EXTERNAL_PRODUCER_END
```

## Restart External Systems

```mermaid
flowchart TD
    EXECUTE_COMMAND["Dispatch the Command — see § execute-command<br/>category = command<br/>command = gh optivem system start --restart --external-only<br/>task-name = restart-external-systems"]
    RESTART_EXTERNAL_SYSTEMS_END(( ))

    EXECUTE_COMMAND --> RESTART_EXTERNAL_SYSTEMS_END
```

## Code & Architecture Review

```mermaid
flowchart TD
    RESET_CODE_REVIEW[[Reset Review State]]
    RUN_REVIEWER["Review Code & Architecture"]
    SUMMARIZE_REFACTORING_PLAN[[Summarize the Refactoring Plan]]
    GATE_REFACTORING_NEEDED{Refactoring Needed?}
    APPROVE_PLAN["Approve the Refactoring Plan — see § approve<br/>category = human"]
    HUMAN_REVIEW[[Human Review]]
    GATE_PLAN_APPROVED{Plan Approved?}
    GATE_HUMAN_ISSUES{Issues Found?}
    GATE_SYSTEM_PLAN_PRESENT{System Refactoring Planned?}
    REFACTORING_PLAN_DECLINED_END(( ))
    UPDATE_GUIDELINES[Fix Issues and Update Guidelines — see § update-guidelines]
    REVIEW_CODE_AND_ARCHITECTURE_END(( ))
    EXECUTE_SYSTEM_PLAN[Execute the System Refactoring Plan — see § refactor-system-structure]
    GATE_TEST_PLAN_PRESENT{Test Refactoring Planned?}
    COMPILE_TESTS["Compile Tests<br/>task-name = update-guidelines"]
    EXECUTE_TEST_PLAN[Execute the Test Refactoring Plan — see § refactor-test-structure]
    BUILD_SYSTEM[Build the System — see § build-system]
    START_SYSTEM[Start the System — see § start-system-restart]
    VERIFY_TESTS_PASS["Verify Tests Pass<br/>suite = <br/>test-names = <br/>test-use-cases = "]
    COMMIT_GUIDELINES["Commit Fixes and Guidelines — see § commit<br/>category = system-commit<br/>layer = GUIDELINES"]
    GUIDELINES_LOOP_EXHAUSTED((⚡))

    RESET_CODE_REVIEW --> RUN_REVIEWER
    RUN_REVIEWER --> SUMMARIZE_REFACTORING_PLAN
    SUMMARIZE_REFACTORING_PLAN --> GATE_REFACTORING_NEEDED
    GATE_REFACTORING_NEEDED -- Yes --> APPROVE_PLAN
    GATE_REFACTORING_NEEDED -- No --> HUMAN_REVIEW
    APPROVE_PLAN --> GATE_PLAN_APPROVED
    GATE_PLAN_APPROVED -- Approved --> GATE_SYSTEM_PLAN_PRESENT
    GATE_PLAN_APPROVED -- Rejected --> REFACTORING_PLAN_DECLINED_END
    GATE_SYSTEM_PLAN_PRESENT -- Yes --> EXECUTE_SYSTEM_PLAN
    GATE_SYSTEM_PLAN_PRESENT -- No --> GATE_TEST_PLAN_PRESENT
    EXECUTE_SYSTEM_PLAN --> GATE_TEST_PLAN_PRESENT
    GATE_TEST_PLAN_PRESENT -- Yes --> EXECUTE_TEST_PLAN
    GATE_TEST_PLAN_PRESENT -- No --> HUMAN_REVIEW
    EXECUTE_TEST_PLAN --> HUMAN_REVIEW
    HUMAN_REVIEW --> GATE_HUMAN_ISSUES
    GATE_HUMAN_ISSUES -- Yes --> UPDATE_GUIDELINES
    GATE_HUMAN_ISSUES -- No --> REVIEW_CODE_AND_ARCHITECTURE_END
    UPDATE_GUIDELINES --> COMPILE_TESTS
    COMPILE_TESTS --> BUILD_SYSTEM
    BUILD_SYSTEM --> START_SYSTEM
    START_SYSTEM --> VERIFY_TESTS_PASS
    VERIFY_TESTS_PASS --> COMMIT_GUIDELINES
    COMMIT_GUIDELINES --> HUMAN_REVIEW

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class HUMAN_REVIEW,RESET_CODE_REVIEW,SUMMARIZE_REFACTORING_PLAN serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class GUIDELINES_LOOP_EXHAUSTED errorEndNode
```

## Review Code & Architecture

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = code-architecture-reviewer<br/>category = command<br/>reviewer = <br/>task-name = review-code-architecture"]
    REVIEW_CODE_ARCHITECTURE_END(( ))

    EXECUTE_AGENT --> REVIEW_CODE_ARCHITECTURE_END
    REVIEW-CODE-ARCHITECTURE_OUTPUTS[/"refactoring-needed: bool<br/>system-refactoring-plan?: string<br/>test-refactoring-plan?: string<br/>findings?: string<br/>refactor-use-case-ids?: string-list"/]
    REVIEW_CODE_ARCHITECTURE_END -. produces .-> REVIEW-CODE-ARCHITECTURE_OUTPUTS

    classDef outputNode fill:#e7f0ff,stroke:#004085,stroke-width:1px,stroke-dasharray:4 2,color:#000000
    class REVIEW-CODE-ARCHITECTURE_OUTPUTS outputNode
```

## Review PR

```mermaid
flowchart TD
    OPEN_REVIEW_PR[[Open the PR and Wait for Its Merge]]
    REVIEW_PR_END(( ))

    OPEN_REVIEW_PR --> REVIEW_PR_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class OPEN_REVIEW_PR serviceNode
```

## Setup Tests

```mermaid
flowchart TD
    EXECUTE_COMMAND["Dispatch the Command — see § execute-command<br/>category = command<br/>command = gh optivem system-test setup<br/>task-name = setup-tests"]
    SETUP_TESTS_END(( ))

    EXECUTE_COMMAND --> SETUP_TESTS_END
```

## Start System (Restart)

```mermaid
flowchart TD
    EXECUTE_COMMAND["Dispatch the Command — see § execute-command<br/>category = command<br/>command = gh optivem system start --restart<br/>task-name = start-system-restart"]
    START_SYS_RESTART_END(( ))

    EXECUTE_COMMAND --> START_SYS_RESTART_END
```

## Stop System

```mermaid
flowchart TD
    EXECUTE_COMMAND["Dispatch the Command — see § execute-command<br/>category = command<br/>command = gh optivem system stop<br/>task-name = stop-system"]
    SYSTEM_STOPPED_END(( ))

    EXECUTE_COMMAND --> SYSTEM_STOPPED_END
```

## Tidy and Review Tests

```mermaid
flowchart TD
    START_TIDY_TESTS_BRANCH[[Check Out the Tests Branch]]
    REFACTOR_AND_VERIFY_TESTS[Tidy and Verify Tests — see § refactor-and-verify-tests]
    OPEN_TESTS_PR[[Open the Tests PR and Wait for Its Merge]]
    TIDY_AND_REVIEW_TESTS_END(( ))

    START_TIDY_TESTS_BRANCH --> REFACTOR_AND_VERIFY_TESTS
    REFACTOR_AND_VERIFY_TESTS --> OPEN_TESTS_PR
    OPEN_TESTS_PR --> TIDY_AND_REVIEW_TESTS_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class OPEN_TESTS_PR,START_TIDY_TESTS_BRANCH serviceNode
```

## Tidy Tests

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = test-refactorer<br/>category = test-agent<br/>task-name = tidy-tests"]
    TIDY_TESTS_END(( ))

    EXECUTE_AGENT --> TIDY_TESTS_END
```

## Update External System Driver Adapters

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = external-system-driver-adapter-updater<br/>category = system-agent<br/>task-name = update-external-system-driver-adapters"]
    UPDATE_EXT_DA_END(( ))

    EXECUTE_AGENT --> UPDATE_EXT_DA_END
```

## Update Guidelines

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = guidelines-updater<br/>category = system-agent<br/>task-name = update-guidelines"]
    UPDATE_GUIDELINES_END(( ))

    EXECUTE_AGENT --> UPDATE_GUIDELINES_END
```

## Update System

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = system-updater<br/>category = system-agent<br/>task-name = update-system"]
    UPDATE_SYS_END(( ))

    EXECUTE_AGENT --> UPDATE_SYS_END
```

## Update System Driver Adapters

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = system-driver-adapter-updater<br/>category = system-agent<br/>task-name = update-system-driver-adapters"]
    UPDATE_SYS_DA_END(( ))

    EXECUTE_AGENT --> UPDATE_SYS_DA_END
```

## Verify Inner Loop

```mermaid
flowchart TD
    RUN_COMPONENT_TESTS["Run Component Tests — see § execute-command<br/>category = command<br/>scope-task-name = implement-system<br/>task-name = verify-inner-loop"]
    RUN_MUTATION_GATE["Run Mutation Gate — see § execute-command<br/>category = command<br/>scope-task-name = implement-system<br/>task-name = verify-inner-loop"]
    VERIFY_INNER_LOOP_END(( ))

    RUN_COMPONENT_TESTS --> RUN_MUTATION_GATE
    RUN_MUTATION_GATE --> VERIFY_INNER_LOOP_END
```

## Verify System Unchanged

```mermaid
flowchart TD
    CHECK_SYSTEM_UNCHANGED[[Diff the System Code Against the Start Commit]]
    GATE_SYSTEM_UNCHANGED{System Code Unchanged?}
    CHECK_NO_ASSERTION_REMOVED[[Check No Assertion Was Removed]]
    SYSTEM_CHANGED_HALT((⚡))
    GATE_NO_ASSERTION_REMOVED{No Assertion Removed?}
    VERIFY_SYSTEM_UNCHANGED_END(( ))
    ASSERTION_REMOVED_HALT((⚡))

    CHECK_SYSTEM_UNCHANGED --> GATE_SYSTEM_UNCHANGED
    GATE_SYSTEM_UNCHANGED -- Yes --> CHECK_NO_ASSERTION_REMOVED
    GATE_SYSTEM_UNCHANGED -- No --> SYSTEM_CHANGED_HALT
    CHECK_NO_ASSERTION_REMOVED --> GATE_NO_ASSERTION_REMOVED
    GATE_NO_ASSERTION_REMOVED -- Yes --> VERIFY_SYSTEM_UNCHANGED_END
    GATE_NO_ASSERTION_REMOVED -- No --> ASSERTION_REMOVED_HALT

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_NO_ASSERTION_REMOVED,CHECK_SYSTEM_UNCHANGED serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class ASSERTION_REMOVED_HALT,SYSTEM_CHANGED_HALT errorEndNode
```

## Write and Review Legacy Use Case Diagram

```mermaid
flowchart TD
    WRITE_USE_CASE_DIAGRAM[Write the Use Case Diagram — see § write-legacy-use-case-diagram]
    CHECK_EXISTING_COVERAGE_UNCHANGED[[Check Existing Coverage Is Unchanged]]
    SAFETY_GATE_USE_CASE_DIAGRAM[Safety Gate — see § verify-system-unchanged]
    OPEN_REVIEW_PR[[Open the Diagram PR and Wait for Its Merge]]
    WRITE_AND_REVIEW_LEGACY_USE_CASE_DIAGRAM_END(( ))

    WRITE_USE_CASE_DIAGRAM --> CHECK_EXISTING_COVERAGE_UNCHANGED
    CHECK_EXISTING_COVERAGE_UNCHANGED --> SAFETY_GATE_USE_CASE_DIAGRAM
    SAFETY_GATE_USE_CASE_DIAGRAM --> OPEN_REVIEW_PR
    OPEN_REVIEW_PR --> WRITE_AND_REVIEW_LEGACY_USE_CASE_DIAGRAM_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_EXISTING_COVERAGE_UNCHANGED,OPEN_REVIEW_PR serviceNode
```

## Write and Review Legacy Use Case Spec

```mermaid
flowchart TD
    CHECK_USE_CASE_SPECCED[[Check Whether the Use Case Has a Spec]]
    GATE_USE_CASE_SPECCED{Already Specced?}
    WRITE_AND_REVIEW_LEGACY_USE_CASE_SPEC_END(( ))
    WRITE_SPEC[Write the Use Case Spec — see § write-legacy-use-case-spec]
    NEXT_UNSPECCED_DEPENDENCY[[Find a Dependency With No Spec Yet]]
    GATE_DEPENDENCY_TO_SPEC{Dependency to Spec?}
    WRITE_DEPENDENCY_SPEC[Write the Dependency's Spec — see § write-legacy-use-case-spec]
    CHECK_EXISTING_COVERAGE_UNCHANGED[[Check Existing Coverage Is Unchanged]]
    SAFETY_GATE_SPEC[Safety Gate — see § verify-system-unchanged]
    OPEN_REVIEW_PR[[Open the Spec PR and Wait for Its Merge]]

    CHECK_USE_CASE_SPECCED --> GATE_USE_CASE_SPECCED
    GATE_USE_CASE_SPECCED -- Yes --> WRITE_AND_REVIEW_LEGACY_USE_CASE_SPEC_END
    GATE_USE_CASE_SPECCED -- No --> WRITE_SPEC
    WRITE_SPEC --> NEXT_UNSPECCED_DEPENDENCY
    NEXT_UNSPECCED_DEPENDENCY --> GATE_DEPENDENCY_TO_SPEC
    GATE_DEPENDENCY_TO_SPEC -- Yes --> WRITE_DEPENDENCY_SPEC
    GATE_DEPENDENCY_TO_SPEC -- No --> CHECK_EXISTING_COVERAGE_UNCHANGED
    CHECK_EXISTING_COVERAGE_UNCHANGED --> SAFETY_GATE_SPEC
    WRITE_DEPENDENCY_SPEC --> NEXT_UNSPECCED_DEPENDENCY
    SAFETY_GATE_SPEC --> OPEN_REVIEW_PR
    OPEN_REVIEW_PR --> WRITE_AND_REVIEW_LEGACY_USE_CASE_SPEC_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_EXISTING_COVERAGE_UNCHANGED,CHECK_USE_CASE_SPECCED,NEXT_UNSPECCED_DEPENDENCY,OPEN_REVIEW_PR serviceNode
```

## Write Legacy Acceptance Tests

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = legacy-acceptance-test-writer<br/>category = test-agent<br/>read-system-surface = true<br/>reviewer = <br/>task-name = write-legacy-acceptance-tests"]
    WRITE_LEGACY_ACCEPTANCE_TESTS_END(( ))

    EXECUTE_AGENT --> WRITE_LEGACY_ACCEPTANCE_TESTS_END
    WRITE-LEGACY-ACCEPTANCE-TESTS_OUTPUTS[/"test-names: string-list<br/>scope-exception-files?: string-list<br/>scope-exception-reason?: string"/]
    WRITE_LEGACY_ACCEPTANCE_TESTS_END -. produces .-> WRITE-LEGACY-ACCEPTANCE-TESTS_OUTPUTS

    classDef outputNode fill:#e7f0ff,stroke:#004085,stroke-width:1px,stroke-dasharray:4 2,color:#000000
    class WRITE-LEGACY-ACCEPTANCE-TESTS_OUTPUTS outputNode
```

## Write Legacy Use Case Diagram

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = legacy-use-case-diagram-writer<br/>category = test-agent<br/>task-name = write-legacy-use-case-diagram"]
    WRITE_LEGACY_USE_CASE_DIAGRAM_END(( ))

    EXECUTE_AGENT --> WRITE_LEGACY_USE_CASE_DIAGRAM_END
```

## Write Legacy Use Case Spec

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = legacy-use-case-spec-writer<br/>category = test-agent<br/>task-name = write-legacy-use-case-spec"]
    WRITE_LEGACY_USE_CASE_SPEC_END(( ))

    EXECUTE_AGENT --> WRITE_LEGACY_USE_CASE_SPEC_END
```

## Write and Verify the Story's Test Side

```mermaid
flowchart TD
    WRITE_STORY_TESTS["Write the Acceptance Tests, DSL and Drivers — see § write-story-tests<br/>test-category = acceptance"]
    COMPILE_TESTS[Compile Tests]
    START_SYSTEM["Start System<br/>system-suite = acceptance"]
    VERIFY_TESTS_FAIL_ACCEPTANCE["Verify Acceptance Tests Fail — see § verify-tests-fail<br/>suite = acceptance"]
    CHECK_WEAK_ASSERTIONS[[Check New Tests Assert an Outcome]]
    GATE_WEAK_ASSERTIONS_OK{New Tests Assert an Outcome?}
    COMMIT_TEST_SIDE["Commit Acceptance Tests, DSL and Drivers — see § commit<br/>category = test-commit<br/>layer = ACCEPTANCE TESTS"]
    FIX_WEAK_ASSERTIONS[Strengthen the Weak Assertions — see § fix-story-weak-assertions]
    VALIDATE_CHANNELS_REGISTERED[[Validate Touched Channels Are Configured]]
    WRITE_STORY_TEST_SIDE_END(( ))
    HAND_WEAK_ASSERTIONS_TO_HUMAN["Hand the Ticket to a Person — see § hand-to-human<br/>decision = the listed tests still assert no outcome (or only success / no error) after the fixer's retry. Strengthen each assertion to pin the outcome the acceptance criteria ask for, or say what it must check, then remove the label.<br/>gate = Check new tests assert an outcome (the fixer's retry)"]
    WEAK_ASSERTIONS_EXHAUSTED((⚡))

    WRITE_STORY_TESTS --> COMPILE_TESTS
    COMPILE_TESTS --> START_SYSTEM
    START_SYSTEM --> VERIFY_TESTS_FAIL_ACCEPTANCE
    VERIFY_TESTS_FAIL_ACCEPTANCE --> CHECK_WEAK_ASSERTIONS
    CHECK_WEAK_ASSERTIONS --> GATE_WEAK_ASSERTIONS_OK
    GATE_WEAK_ASSERTIONS_OK -- Yes --> COMMIT_TEST_SIDE
    GATE_WEAK_ASSERTIONS_OK -- No --> FIX_WEAK_ASSERTIONS
    FIX_WEAK_ASSERTIONS --> COMPILE_TESTS
    HAND_WEAK_ASSERTIONS_TO_HUMAN --> WEAK_ASSERTIONS_EXHAUSTED
    COMMIT_TEST_SIDE --> VALIDATE_CHANNELS_REGISTERED
    VALIDATE_CHANNELS_REGISTERED --> WRITE_STORY_TEST_SIDE_END

    classDef serviceNode fill:#ffffff,stroke:#000000,stroke-width:1px,color:#000000
    class CHECK_WEAK_ASSERTIONS,VALIDATE_CHANNELS_REGISTERED serviceNode

    classDef errorEndNode fill:#ffffff,stroke:#dc3545,stroke-width:2px,color:#000000
    class WEAK_ASSERTIONS_EXHAUSTED errorEndNode
```

## Write the Story's Test Side

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = story-test-writer<br/>approver-role = QA and/or Developers<br/>category = test-agent<br/>reviewer = <br/>task-name = write-story-tests"]
    WRITE_STORY_TESTS_END(( ))

    EXECUTE_AGENT --> WRITE_STORY_TESTS_END
    WRITE-STORY-TESTS_OUTPUTS[/"test-names: string-list<br/>scope-exception-files?: string-list<br/>scope-exception-reason?: string"/]
    WRITE_STORY_TESTS_END -. produces .-> WRITE-STORY-TESTS_OUTPUTS

    classDef outputNode fill:#e7f0ff,stroke:#004085,stroke-width:1px,stroke-dasharray:4 2,color:#000000
    class WRITE-STORY-TESTS_OUTPUTS outputNode
```

## Write External System Stub-Fidelity Tests

```mermaid
flowchart TD
    EXECUTE_AGENT["Dispatch the Agent — see § execute-agent<br/>agent = stub-fidelity-test-writer<br/>category = test-agent<br/>task-name = write-stub-fidelity-tests"]
    WSFT_END(( ))

    EXECUTE_AGENT --> WSFT_END
    WRITE-STUB-FIDELITY-TESTS_OUTPUTS[/"isolated-test-names?: string-list<br/>scope-exception-files?: string-list<br/>scope-exception-reason?: string"/]
    WSFT_END -. produces .-> WRITE-STUB-FIDELITY-TESTS_OUTPUTS

    classDef outputNode fill:#e7f0ff,stroke:#004085,stroke-width:1px,stroke-dasharray:4 2,color:#000000
    class WRITE-STUB-FIDELITY-TESTS_OUTPUTS outputNode
```

