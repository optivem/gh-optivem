package main

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/build/stacklock"
)

func ownerFor(root string) stacklock.Owner {
	return stacklock.Owner{CheckoutRoot: root, SystemsPath: root + "/docker/systems.yaml", Started: time.Now()}
}

func stubRunning(t *testing.T, running bool, err error) {
	t.Helper()
	orig := stackProjectRunning
	t.Cleanup(func() { stackProjectRunning = orig })
	stackProjectRunning = func(string, string) (bool, error) { return running, err }
}

func TestClaimStackOwner_RecordsOwner(t *testing.T) {
	dir := t.TempDir()
	stubRunning(t, false, nil)
	me := ownerFor("/work/a")
	if err := claimStackOwner(dir, []string{"shop"}, me, false, ".", &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := stacklock.ReadOwner(dir, "shop")
	if err != nil || !ok || !got.Same(me) {
		t.Fatalf("owner not recorded: %+v %v %v", got, ok, err)
	}
	// The same owner starting again is fine.
	if err := claimStackOwner(dir, []string{"shop"}, me, false, ".", &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
}

func TestClaimStackOwner_RefusesDifferentOwnerWhileRunning(t *testing.T) {
	dir := t.TempDir()
	stubRunning(t, true, nil)
	a, b := ownerFor("/work/a"), ownerFor("/work/b")
	if err := stacklock.WriteOwner(dir, "shop", a); err != nil {
		t.Fatal(err)
	}
	err := claimStackOwner(dir, []string{"shop"}, b, false, ".", &bytes.Buffer{})
	var oe *stackOwnerError
	if !errors.As(err, &oe) || !strings.Contains(err.Error(), "--take-over") || !strings.Contains(err.Error(), "/work/a") {
		t.Fatalf("want owner refusal naming the owner and --take-over, got %v", err)
	}
	if got, _, _ := stacklock.ReadOwner(dir, "shop"); !got.Same(a) {
		t.Fatal("a refused start must leave the record untouched")
	}
	// A different systems.yaml in the same checkout is also a different owner.
	c := a
	c.SystemsPath = "/work/a/other/systems.yaml"
	if err := claimStackOwner(dir, []string{"shop"}, c, false, ".", &bytes.Buffer{}); err == nil {
		t.Fatal("a different systems.yaml must be refused")
	}
}

func TestClaimStackOwner_TakeOverReplaces(t *testing.T) {
	dir := t.TempDir()
	stubRunning(t, true, nil)
	if err := stacklock.WriteOwner(dir, "shop", ownerFor("/work/a")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	b := ownerFor("/work/b")
	if err := claimStackOwner(dir, []string{"shop"}, b, true, ".", &out); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := stacklock.ReadOwner(dir, "shop"); !got.Same(b) {
		t.Fatal("take-over must replace the record")
	}
	if !strings.Contains(out.String(), "Taking over") {
		t.Fatalf("take-over must say so: %q", out.String())
	}
}

func TestClaimStackOwner_ReclaimsRecordWithNoRunningContainers(t *testing.T) {
	dir := t.TempDir()
	stubRunning(t, false, nil)
	if err := stacklock.WriteOwner(dir, "shop", ownerFor("/work/a")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	b := ownerFor("/work/b")
	if err := claimStackOwner(dir, []string{"shop"}, b, false, ".", &out); err != nil {
		t.Fatalf("a record with nothing running must be reclaimed: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("reclaim must be silent, got %q", out.String())
	}
	if got, _, _ := stacklock.ReadOwner(dir, "shop"); !got.Same(b) {
		t.Fatal("record must now name the new owner")
	}
}

func TestClaimStackOwner_DockerQueryFailureIsNotReclaim(t *testing.T) {
	dir := t.TempDir()
	stubRunning(t, false, errors.New("docker down"))
	if err := stacklock.WriteOwner(dir, "shop", ownerFor("/work/a")); err != nil {
		t.Fatal(err)
	}
	err := claimStackOwner(dir, []string{"shop"}, ownerFor("/work/b"), false, ".", &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "docker down") {
		t.Fatalf("an unanswerable running check must fail, got %v", err)
	}
}

func TestWarnStackOwner_OnlyWarns(t *testing.T) {
	dir := t.TempDir()
	if err := stacklock.WriteOwner(dir, "shop", ownerFor("/work/a")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	warnStackOwner(dir, []string{"shop"}, ownerFor("/work/b"), &out)
	if !strings.Contains(out.String(), "warning") || !strings.Contains(out.String(), "/work/a") {
		t.Fatalf("different owner must warn: %q", out.String())
	}
	out.Reset()
	warnStackOwner(dir, []string{"shop"}, ownerFor("/work/a"), &out)
	warnStackOwner(dir, []string{"other"}, ownerFor("/work/a"), &out)
	if out.Len() != 0 {
		t.Fatalf("same owner / no record must not warn: %q", out.String())
	}
}

func TestClearStackOwner(t *testing.T) {
	dir := t.TempDir()
	if err := stacklock.WriteOwner(dir, "shop", ownerFor("/work/a")); err != nil {
		t.Fatal(err)
	}
	if err := clearStackOwner(dir, []string{"shop", "never-started"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stacklock.OwnerPath(dir, "shop")); !os.IsNotExist(err) {
		t.Fatal("stop/clean must remove the record")
	}
}

func TestSystemStartHasTakeOverFlag(t *testing.T) {
	if newSystemStartCmd().Flags().Lookup("take-over") == nil {
		t.Fatal("system start must have --take-over")
	}
}

func TestCheckStackOwner_WritesNothing(t *testing.T) {
	dir := t.TempDir()
	stubRunning(t, false, nil)
	if err := checkStackOwner(dir, []string{"shop"}, ownerFor("/work/a"), false, ".", &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := stacklock.ReadOwner(dir, "shop"); ok {
		t.Fatal("the check must not record an owner; that happens after a successful start")
	}
	if err := recordStackOwner(dir, []string{"shop"}, ownerFor("/work/a")); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := stacklock.ReadOwner(dir, "shop"); !ok {
		t.Fatal("recordStackOwner must record")
	}
}

func TestCheckStackOwner_StopFromOtherOwnerRefusesUnlessTakeOver(t *testing.T) {
	dir := t.TempDir()
	stubRunning(t, true, nil)
	if err := stacklock.WriteOwner(dir, "shop", ownerFor("/work/a")); err != nil {
		t.Fatal(err)
	}
	b := ownerFor("/work/b")
	if err := checkStackOwner(dir, []string{"shop"}, b, false, ".", &bytes.Buffer{}); err == nil {
		t.Fatal("stop from another owner must refuse")
	}
	if err := checkStackOwner(dir, []string{"shop"}, b, true, ".", &bytes.Buffer{}); err != nil {
		t.Fatalf("--take-over must allow it: %v", err)
	}
}

func TestCheckStackOwner_CorruptRecord(t *testing.T) {
	dir := t.TempDir()
	stubRunning(t, true, nil)
	if err := os.WriteFile(stacklock.OwnerPath(dir, "shop"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	me := ownerFor("/work/a")
	err := checkStackOwner(dir, []string{"shop"}, me, false, ".", &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "--take-over") {
		t.Fatalf("a corrupt record must fail naming --take-over, got %v", err)
	}
	var out bytes.Buffer
	if err := claimStackOwner(dir, []string{"shop"}, me, true, ".", &out); err != nil {
		t.Fatalf("--take-over must replace a corrupt record: %v", err)
	}
	if got, ok, err := stacklock.ReadOwner(dir, "shop"); err != nil || !ok || !got.Same(me) {
		t.Fatalf("record not replaced: %+v %v %v", got, ok, err)
	}
}
