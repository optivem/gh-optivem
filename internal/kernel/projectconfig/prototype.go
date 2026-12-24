package projectconfig

// PrototypePathKey is the scope key and placeholder naming the folder of the
// prototype approved in kickoff. It is no gh-optivem.yaml key: the folder is
// always PrototypePath. An agent gets it only for a dispatch that builds or draws
// screens, in a repo that has the folder (clauderun.withPrototype).
const PrototypePathKey = "prototype-path"

// PrototypePath is the repo-relative folder kickoff keeps the prototype in.
const PrototypePath = "docs/prototype"
