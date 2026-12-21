// Package version provides build-time version information.
package version

import "fmt"

// Version is set at build time via -ldflags "-X github.com/optivem/gh-optivem/internal/kernel/version.Version=v1.0.0"
var Version = "dev"

// TemplateRef is the optivem/greeter (template) commit SHA baked into this build.
// Set at release time via -ldflags "-X github.com/optivem/gh-optivem/internal/kernel/version.TemplateRef=<40-char SHA>"
// Empty in dev builds — resolveTemplateRef() falls back to the latest meta-v* release.
var TemplateRef = ""

// TemplateTag is an optional human-readable tag (e.g. "v1.0.7-rc.26") pointing at TemplateRef.
// Set at release time via -ldflags "-X github.com/optivem/gh-optivem/internal/kernel/version.TemplateTag=<tag>"
// May be empty if no tag points at the verified SHA.
var TemplateTag = ""

// Full returns a multi-line human-readable version string:
//
//	gh-optivem v1.4.2
//	template:  v1.2.3 (abc1234...)     ← when TemplateTag is set
//	template:  abc1234...              ← when TemplateTag is empty but TemplateRef is set
//	template:  HEAD (dev build)        ← when both are empty
func Full() string {
	var template string
	switch {
	case TemplateTag != "" && TemplateRef != "":
		template = fmt.Sprintf("%s (%s)", TemplateTag, TemplateRef)
	case TemplateRef != "":
		template = TemplateRef
	default:
		template = "HEAD (dev build)"
	}
	return fmt.Sprintf("gh-optivem %s\ntemplate:  %s", Version, template)
}
