// Command toolchainversions is the CI entry point that tells the acceptance
// test action which Java, .NET and Node.js versions to install. It reads the
// toolchains: block of optivem/greeter's template.yaml at the ref `init` will
// scaffold from, and appends `java=`, `dotnet=` and `node=` (major versions)
// to the file named by -output (GITHUB_OUTPUT in CI).
//
//	go run ./internal/config/cmd/toolchainversions -template-ref main -output "$GITHUB_OUTPUT"
//
// An empty -template-ref resolves like init's --template-ref: the latest
// meta-v* release. A missing block or key is an error naming the file and key.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/optivem/gh-optivem/internal/config"
)

func main() {
	ref := flag.String("template-ref", "", "optivem/greeter ref to read template.yaml at; empty: the ref init resolves")
	output := flag.String("output", "", "file to append java=/dotnet=/node= lines to (GITHUB_OUTPUT); required")
	flag.Parse()
	if err := run(os.Stdout, *ref, *output); err != nil {
		fmt.Fprintf(os.Stderr, "::error::toolchainversions: %v\n", err)
		os.Exit(1)
	}
}

func run(report io.Writer, templateRef, output string) error {
	if output == "" {
		return fmt.Errorf("-output is required (pass \"$GITHUB_OUTPUT\")")
	}
	m, _, err := config.LoadTemplateManifest(templateRef)
	if err != nil {
		return err
	}
	tc := m.Toolchains
	if tc == nil {
		return fmt.Errorf("%s has no toolchains: block; add toolchains.java, toolchains.dotnet and toolchains.node", m.Source)
	}

	f, err := os.OpenFile(output, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open %s: %w", output, err)
	}
	if _, err := fmt.Fprintf(f, "java=%d\ndotnet=%d\nnode=%d\n", tc.Java, tc.Dotnet, tc.Node); err != nil {
		f.Close()
		return fmt.Errorf("write %s: %w", output, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", output, err)
	}
	_, err = fmt.Fprintf(report, "%s: java %d, dotnet %d, node %d\n", m.Source, tc.Java, tc.Dotnet, tc.Node)
	return err
}
