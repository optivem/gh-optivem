// Command pickgate is the CI entry point of the acceptance pipeline's pick
// gate. It reads changed paths (one per line, as `git diff --name-only`
// prints them) on stdin, appends `track=` and `core-changed=` to the file
// named by -output (GITHUB_OUTPUT in CI), and prints a Markdown report on
// stdout.
//
//	git diff --name-only --no-renames v1.2.3 HEAD | go run ./internal/releasetrack/cmd/pickgate -output "$GITHUB_OUTPUT"
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/optivem/gh-optivem/internal/releasetrack"
)

func main() {
	output := flag.String("output", "", "file to append track=/core-changed= lines to (GITHUB_OUTPUT); required")
	flag.Parse()
	if err := run(os.Stdin, os.Stdout, *output); err != nil {
		fmt.Fprintf(os.Stderr, "::error::pickgate: %v\n", err)
		os.Exit(1)
	}
}

func run(in io.Reader, report io.Writer, output string) error {
	if output == "" {
		return fmt.Errorf("-output is required (pass \"$GITHUB_OUTPUT\")")
	}
	var paths []string
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		paths = append(paths, sc.Text())
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("read changed paths from stdin: %w", err)
	}
	d := releasetrack.Decide(paths)

	f, err := os.OpenFile(output, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open %s: %w", output, err)
	}
	if _, err := fmt.Fprintf(f, "track=%s\ncore-changed=%t\n", d.Track, d.CoreChanged); err != nil {
		f.Close()
		return fmt.Errorf("write %s: %w", output, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", output, err)
	}
	_, err = io.WriteString(report, d.Report())
	return err
}
