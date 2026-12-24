package projectconfig

// MockupsPathKey is the scope key and placeholder naming the folder of the
// mockups approved in kickoff. It is no gh-optivem.yaml key: the folder is
// always MockupsPath. An agent gets it only for a dispatch that builds or draws
// screens, in a repo that has the folder (clauderun.withMockups).
const MockupsPathKey = "mockups-path"

// MockupsPath is the repo-relative folder kickoff keeps the mockups in.
const MockupsPath = "docs/mockups"
