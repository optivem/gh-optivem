package kickoff

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
)

// MockupsSource is where the user's own mockups are.
type MockupsSource struct {
	Path string // a folder or .zip file; "" stops
	Name string // what messages call it; Path when empty
	// Done, when set, is called once Path is not needed any more: its content
	// was copied or refused.
	Done func()
}

func (s MockupsSource) name() string {
	if s.Name != "" {
		return s.Name
	}
	return s.Path
}

// MaxZipBytes is how large a mockups zip may be, unpacked.
func MaxZipBytes() int64 { return maxZipBytes }

var uploadRe = regexp.MustCompile(`^upload-\d+\.zip$`)

// SaveMockupsUpload writes a zip the user picked on the review page to a new
// file in mockupsUploads and returns its path. On an error nothing is left.
func SaveMockupsUpload(l Layout, r io.Reader) (path string, err error) {
	if err := makeRunDataDir(l); err != nil {
		return "", err
	}
	dir := l.Abs(mockupsUploads)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "upload-*.zip")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(f, r)
	if err = errors.Join(err, f.Close()); err != nil {
		return "", errors.Join(err, RemoveMockupsUpload(f.Name()))
	}
	return f.Name(), nil
}

// RemoveMockupsUpload removes a file of SaveMockupsUpload, and its folder when
// that is empty then.
func RemoveMockupsUpload(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove the copy of the zip you picked: %w", err)
	}
	os.Remove(filepath.Dir(path)) // fails when it holds another upload, which stays
	return nil
}

// RemoveOldMockupsUploads removes the uploads a killed run left behind. It
// takes only files with the name SaveMockupsUpload gives, in a real folder.
func RemoveOldMockupsUploads(l Layout) error {
	dir := l.Abs(mockupsUploads)
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !info.IsDir() {
		return nil
	}
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var problems []error
	for _, e := range entries {
		if e.Type().IsRegular() && uploadRe.MatchString(e.Name()) {
			problems = append(problems, RemoveMockupsUpload(filepath.Join(dir, e.Name())))
		}
	}
	return errors.Join(problems...)
}
