package kickoff

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	minDescriptionChars = 20
	minDescriptionWords = 4
	maxDescriptionChars = 20000
)

// ValidateDescription is the single check applied to the product description
// whichever way it arrives (flag, file, interactive prompt, or hand-written
// docs/product.md). The answers to the questions of the description need every
// required one; any other text needs only a few words.
func ValidateDescription(text string) error {
	t := strings.TrimSpace(text)
	if t == "" {
		return errors.New("the product description is empty")
	}
	if len(t) > maxDescriptionChars {
		return fmt.Errorf("the product description is too long (%d characters, maximum %d): keep it to a short informal description", len(t), maxDescriptionChars)
	}
	if d := ParseDescription(t); d != nil {
		return d.complete()
	}
	if len(t) < minDescriptionChars || len(strings.Fields(t)) < minDescriptionWords {
		return fmt.Errorf("the product description is too short: write at least a few sentences (minimum %d words, %d characters)", minDescriptionWords, minDescriptionChars)
	}
	return nil
}

// DescriptionInput is where a new description comes from. At most one of Text
// and File may be set; with neither, Prompt (when non-nil) reads it
// interactively.
type DescriptionInput struct {
	Text   string
	File   string
	Prompt func() (string, error)
}

// CaptureDescription validates the description from the chosen source and
// writes it to docs/product.md. It refuses to overwrite an existing file: the
// description is edited in place.
func CaptureDescription(l Layout, in DescriptionInput) error {
	if in.Text != "" && in.File != "" {
		return errors.New("pass either --description or --description-file, not both")
	}
	path := l.Abs(ProductFile)
	if text, there, err := readDescription(l); err != nil {
		return err
	} else if there {
		if err := ValidateDescription(text); err != nil {
			return fmt.Errorf("%s can't be used: %w. Edit the file, then run `gh optivem kickoff` again", ProductFile, err)
		}
		return fmt.Errorf("%s already exists: edit it directly instead of passing a new description", ProductFile)
	}
	var text string
	switch {
	case in.Text != "":
		text = in.Text
	case in.File != "":
		data, err := os.ReadFile(in.File)
		if err != nil {
			return fmt.Errorf("read --description-file: %w", err)
		}
		text = string(data)
	case in.Prompt != nil:
		t, err := in.Prompt()
		if err != nil {
			return err
		}
		text = t
	default:
		return fmt.Errorf("no product description: write %s, or pass --description / --description-file, or run on a terminal to be prompted", ProductFile)
	}
	if err := ValidateDescription(text); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strings.TrimSpace(text)+"\n"), 0o644)
}

// readDescription reads docs/product.md; there says whether it exists.
func readDescription(l Layout) (text string, there bool, err error) {
	data, err := os.ReadFile(l.Abs(ProductFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read %s: %w", ProductFile, err)
	}
	return string(data), true, nil
}
