package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

type fakeCmds struct {
	calls []string
	psOut string
	psErr error
	mem   string
}

func (f *fakeCmds) run(name string, args ...string) (string, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	switch name {
	case "docker":
		return f.psOut, f.psErr
	case "powershell":
		return f.mem, nil
	}
	return "", nil
}

func (f *fakeCmds) ranWslShutdown() bool {
	for _, c := range f.calls {
		if c == "wsl --shutdown" {
			return true
		}
	}
	return false
}

func TestReclaimMemory_WindowsNoOtherContainers(t *testing.T) {
	f := &fakeCmds{}
	var out bytes.Buffer
	if err := reclaimMemory(reclaimEnv{goos: "windows", run: f.run, out: &out}, true); err != nil {
		t.Fatal(err)
	}
	if !f.ranWslShutdown() {
		t.Fatalf("expected wsl --shutdown, calls: %v", f.calls)
	}
}

func TestReclaimMemory_SkipsWhenOtherContainersRun(t *testing.T) {
	f := &fakeCmds{psOut: "abc\ndef\n"}
	var out bytes.Buffer
	if err := reclaimMemory(reclaimEnv{goos: "windows", run: f.run, out: &out}, true); err != nil {
		t.Fatal(err)
	}
	if f.ranWslShutdown() || !strings.Contains(out.String(), "2 other container") {
		t.Fatalf("must skip and say why: %q calls %v", out.String(), f.calls)
	}
}

func TestReclaimMemory_DockerPsErrorFails(t *testing.T) {
	f := &fakeCmds{psErr: errors.New("daemon down")}
	err := reclaimMemory(reclaimEnv{goos: "windows", run: f.run, out: &bytes.Buffer{}}, true)
	if err == nil || f.ranWslShutdown() {
		t.Fatalf("an unknown container state must fail, not shut down: %v", err)
	}
}

func TestReclaimMemory_NoOpOffWindows(t *testing.T) {
	f := &fakeCmds{}
	var out bytes.Buffer
	if err := reclaimMemory(reclaimEnv{goos: "linux", run: f.run, out: &out}, true); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 0 || !strings.Contains(out.String(), "only applies on Windows") {
		t.Fatalf("want a one-line note and no commands: %q %v", out.String(), f.calls)
	}
}

func TestReclaimMemory_HintWithoutFlag(t *testing.T) {
	f := &fakeCmds{mem: "8589934592\r\n"}
	var out bytes.Buffer
	if err := reclaimMemory(reclaimEnv{goos: "windows", run: f.run, out: &out}, false); err != nil {
		t.Fatal(err)
	}
	if f.ranWslShutdown() || !strings.Contains(out.String(), "8.0 GB") || !strings.Contains(out.String(), "--reclaim-memory") {
		t.Fatalf("hint: %q calls %v", out.String(), f.calls)
	}
	out.Reset()
	_ = reclaimMemory(reclaimEnv{goos: "linux", run: f.run, out: &out}, false)
	if out.Len() != 0 {
		t.Fatalf("no hint off Windows: %q", out.String())
	}
}
