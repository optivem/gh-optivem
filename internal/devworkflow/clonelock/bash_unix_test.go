//go:build !windows

package clonelock

import "os/exec"

func testBash() string { p, _ := exec.LookPath("bash"); return p }
