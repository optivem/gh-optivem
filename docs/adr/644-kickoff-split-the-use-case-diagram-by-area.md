# kickoff: split the use case diagram by area

Status: accepted (2026-12-24), optivem/gh-optivem#644

- **Boundaries**: `use-cases.md` holds the use case table first, then one heading with one diagram per area, then the external systems. The sections on dependencies and priorities stay.
- **Writing**: both agents that write this file use areas, the kickoff one and the one for existing systems (`legacy-use-case-diagram-writer.md`), so there is one format.
- **Reading**: every command takes all areas through one shared reader and ignores the dependencies diagram. Today `diagramUseCases` in `internal/atdd/process/actions/use_case_priorities.go` reads only the first diagram and would miss the other areas.
- **Checks**: a use case in no area, or in two, is reported.
- **Dependencies**: none new.
- **Test strategy**: the shared reader with several areas and with a dependencies section; the page's area list with a stand-in agent.
