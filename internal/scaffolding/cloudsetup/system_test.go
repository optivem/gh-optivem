package cloudsetup

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSystemsWithSettings(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"shop", "greeter", "notes"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
		if d != "notes" {
			if err := os.WriteFile(filepath.Join(root, d, "cloud.yaml"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	got, err := SystemsWithSettings([]string{filepath.Join(root, "shop"), filepath.Join(root, "notes"), filepath.Join(root, "greeter")})
	if err != nil {
		t.Fatal(err)
	}
	want := []System{SystemOf(filepath.Join(root, "greeter")), SystemOf(filepath.Join(root, "shop"))}
	if !slices.Equal(got, want) {
		t.Errorf("want %v, got %v", want, got)
	}
}

func TestSplitSystemFlag(t *testing.T) {
	for _, args := range [][]string{{"--yes", "--system", "shop", "--env", "qa"}, {"--yes", "--system=shop", "--env", "qa"}} {
		name, rest, err := SplitSystemFlag(args)
		if err != nil || name != "shop" || !slices.Equal(rest, []string{"--yes", "--env", "qa"}) {
			t.Errorf("%v: got %q %v %v", args, name, rest, err)
		}
	}
	for _, args := range [][]string{{"--system"}, {"--system="}, {"--system", "--yes"}, {"--system", "a", "--system", "b"}} {
		if _, _, err := SplitSystemFlag(args); err == nil {
			t.Errorf("%v: want an error", args)
		}
	}
}

func TestSelectSystem(t *testing.T) {
	systems := []System{{Name: "greeter", Dir: "/w/greeter"}, {Name: "shop", Dir: "/w/shop"}}
	cases := []struct {
		name, flag, input string
		terminal          bool
		want, wantErr     string
	}{
		{name: "number", input: "2\n", terminal: true, want: "shop"},
		{name: "typed name", input: "greeter\r\n", terminal: true, want: "greeter"},
		{name: "empty answer", input: "\n", terminal: true, wantErr: "no system selected"},
		{name: "closed input", terminal: true, wantErr: "no system selected"},
		{name: "number out of range", input: "3\n", terminal: true, wantErr: "unknown system"},
		{name: "flag", flag: "shop", want: "shop"},
		{name: "unknown flag", flag: "bank", terminal: true, wantErr: `unknown system "bank"`},
		{name: "no terminal", input: "1\n", wantErr: "--system"},
	}
	for _, c := range cases {
		got, err := SelectSystem(SelectOptions{Command: "setup", Systems: systems, Name: c.flag, Interactive: c.terminal, In: strings.NewReader(c.input), Out: io.Discard})
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("%s: want an error with %q, got %v %v", c.name, c.wantErr, got, err)
			}
			continue
		}
		if err != nil || got.Name != c.want {
			t.Errorf("%s: want %s, got %v %v", c.name, c.want, got, err)
		}
	}
}

func TestSelectSystem_LeavesTheRestOfTheInput(t *testing.T) {
	in := strings.NewReader("1\nmy-project-id\n")
	if _, err := SelectSystem(SelectOptions{Systems: []System{{Name: "shop"}}, Interactive: true, In: in, Out: io.Discard}); err != nil {
		t.Fatal(err)
	}
	if rest, _ := io.ReadAll(in); string(rest) != "my-project-id\n" {
		t.Errorf("the script's input: got %q", rest)
	}
}
