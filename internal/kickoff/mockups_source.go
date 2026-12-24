package kickoff

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Limits on what a mockups zip may unpack to. Variables so tests can lower them.
var (
	maxZipBytes int64 = 500 << 20
	maxZipFiles       = 10000
)

// sourceFile is one file of the user's mockups: its path inside the mockups
// folder (slash form) and how to read it.
type sourceFile struct {
	rel  string
	open func() (io.ReadCloser, error)
}

// stageMockups checks the user's mockups, a folder or a .zip file, and copies
// them to a new temporary folder next to docs/prototype. The caller moves that
// folder into place or removes it. On an error, which calls the prototype name,
// nothing is left behind.
func stageMockups(l Layout, src, name string) (string, error) {
	info, err := os.Stat(src)
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	var files []sourceFile
	budget := int64(-1) // the user's own folder is not limited
	switch {
	case info.IsDir():
		files, err = folderFiles(src)
	case strings.EqualFold(filepath.Ext(src), ".zip"):
		var r *zip.ReadCloser
		r, err = zip.OpenReader(src)
		if r != nil {
			defer r.Close()
		}
		if err != nil && !errors.Is(err, zip.ErrInsecurePath) { // zipFiles names the insecure path
			return "", fmt.Errorf("%s is not a zip file or is damaged: %w", name, err)
		}
		files, err = zipFiles(r.File)
		budget = maxZipBytes
	default:
		return "", fmt.Errorf("%s: not a folder or a .zip file (pass one with images or HTML files)", name)
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	if !hasMockup(files) {
		return "", fmt.Errorf("%s holds no image (png, jpg, gif, webp, svg) or HTML file", name)
	}
	staged, err := prototypeTempDir(l, "tmp")
	if err != nil {
		return "", err
	}
	if err := copySource(files, staged, budget); err != nil {
		return "", errors.Join(fmt.Errorf("%s: %w", name, err), os.RemoveAll(staged))
	}
	return staged, nil
}

// prototypeTempDir makes a folder next to docs/prototype, on the same disk, so it
// can be renamed into place.
func prototypeTempDir(l Layout, kind string) (string, error) {
	parent := filepath.Dir(l.Abs(PrototypeDir))
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	return os.MkdirTemp(parent, ".prototype-"+kind+"-")
}

func hasMockup(files []sourceFile) bool {
	for _, f := range files {
		if mockupExts[strings.ToLower(path.Ext(f.rel))] {
			return true
		}
	}
	return false
}

// isSystemFile reports a file the operating system added, not the user.
func isSystemFile(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		switch strings.ToLower(part) {
		case "__macosx", ".ds_store", "thumbs.db", "desktop.ini":
			return true
		}
		if strings.HasPrefix(part, "._") {
			return true
		}
	}
	return false
}

func folderFiles(src string) ([]sourceFile, error) {
	var files []sourceFile
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		switch rel = filepath.ToSlash(rel); {
		case rel == ".":
			return errors.New("the folder is a link: give the folder it points to")
		case isSystemFile(rel):
			return nil
		case !d.Type().IsRegular():
			return fmt.Errorf("the folder holds %q, which is a link or another special file: replace it with the file or folder itself", rel)
		}
		files = append(files, sourceFile{rel, func() (io.ReadCloser, error) { return os.Open(p) }})
		return nil
	})
	return files, err
}

var driveRe = regexp.MustCompile(`^[A-Za-z]:`)

// zipFiles checks every entry of a zip before anything is unpacked, and leaves
// out a single folder that holds everything.
func zipFiles(entries []*zip.File) ([]sourceFile, error) {
	var files []sourceFile
	var size uint64
	for _, e := range entries {
		name := strings.ReplaceAll(e.Name, `\`, "/") // some Windows tools write backslashes
		rel := path.Clean(name)
		if strings.HasPrefix(name, "/") || driveRe.MatchString(name) || !filepath.IsLocal(filepath.FromSlash(rel)) {
			return nil, fmt.Errorf("the zip holds %q, a path outside the mockups folder", e.Name)
		}
		if strings.HasSuffix(name, "/") || isSystemFile(rel) {
			continue
		}
		if e.Flags&0x1 != 0 {
			return nil, errors.New("the zip is password-protected: make one without a password")
		}
		if !e.Mode().IsRegular() {
			return nil, fmt.Errorf("the zip holds %q, which is a link or another special file", e.Name)
		}
		size += min(e.UncompressedSize64, uint64(maxZipBytes)+1) // a header can claim anything
		if len(files) == maxZipFiles || size > uint64(maxZipBytes) {
			return nil, errTooLarge()
		}
		files = append(files, sourceFile{rel, e.Open})
	}
	return withoutTopFolder(files), nil
}

func errTooLarge() error {
	return fmt.Errorf("the zip is too large when unpacked (at most %d MB and %d files)", maxZipBytes>>20, maxZipFiles)
}

// withoutTopFolder drops the folder every file sits in, if there is one.
func withoutTopFolder(files []sourceFile) []sourceFile {
	if len(files) == 0 {
		return files
	}
	top, _, _ := strings.Cut(files[0].rel, "/")
	for _, f := range files {
		if !strings.HasPrefix(f.rel, top+"/") {
			return files
		}
	}
	for i := range files {
		files[i].rel = strings.TrimPrefix(files[i].rel, top+"/")
	}
	return files
}

// copySource writes the files under dst. A budget of 0 or more limits the
// bytes really read, whatever the zip's headers claim.
func copySource(files []sourceFile, dst string, budget int64) error {
	limited := budget >= 0
	for _, f := range files {
		in, err := f.open()
		if err != nil {
			return fmt.Errorf("read %s: %w", f.rel, err)
		}
		var from io.Reader = in
		if limited {
			from = io.LimitReader(in, budget+1)
		}
		n, err := writeNew(filepath.Join(dst, filepath.FromSlash(f.rel)), from)
		in.Close()
		if err != nil {
			return fmt.Errorf("copy %s: %w", f.rel, err)
		}
		if budget -= n; limited && budget < 0 {
			return errTooLarge()
		}
	}
	return nil
}

// writeNew writes a file that must not exist yet: a zip can name one twice.
func writeNew(to string, from io.Reader) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return 0, err
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, from)
	return n, errors.Join(err, out.Close())
}
