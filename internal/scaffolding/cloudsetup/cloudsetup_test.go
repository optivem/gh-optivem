package cloudsetup

import (
	"io/fs"
	"reflect"
	"testing"
)

func TestFiles(t *testing.T) {
	want := []Entry{
		{Path: "setup-gcp.sh"},
		{Path: "teardown-gcp.sh"},
		{Path: "check-prereqs.sh"},
		{Path: "setup-custom-domains.sh", MultitierOnly: true},
		{Path: "terraform", Dir: true},
	}
	if got := Files(); !reflect.DeepEqual(got, want) {
		t.Errorf("Files() = %+v, want %+v", got, want)
	}
}

func TestFilesFor(t *testing.T) {
	if got := len(FilesFor("monolith")); got != 4 {
		t.Errorf("monolith entries = %d, want 4 (no custom domains)", got)
	}
	if got := len(FilesFor("multitier")); got != 5 {
		t.Errorf("multitier entries = %d, want 5", got)
	}
}

func TestScripts(t *testing.T) {
	want := []string{"setup-gcp.sh", "teardown-gcp.sh", "check-prereqs.sh", "setup-custom-domains.sh"}
	if got := Scripts(); !reflect.DeepEqual(got, want) {
		t.Errorf("Scripts() = %q, want %q", got, want)
	}
}

func TestParse_CommentsAndQualifiers(t *testing.T) {
	got := parse("# c\n\n a.sh \nb/ multitier\n")
	want := []Entry{{Path: "a.sh"}, {Path: "b", Dir: true, MultitierOnly: true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parse = %+v, want %+v", got, want)
	}
}

// TestBundle_HoldsEveryListedFile: every entry in files.txt is committed under
// bundle/ and embedded, so a plain go build ships the cloud setup files.
func TestBundle_HoldsEveryListedFile(t *testing.T) {
	bundle, ok := Bundle()
	if !ok {
		t.Fatal("Bundle() holds no setup files")
	}
	for _, e := range Files() {
		info, err := fs.Stat(bundle, e.Path)
		if err != nil {
			t.Errorf("bundle is missing %s: %v", e.Path, err)
			continue
		}
		if info.IsDir() != e.Dir {
			t.Errorf("%s: dir = %v, want %v", e.Path, info.IsDir(), e.Dir)
		}
	}
}
