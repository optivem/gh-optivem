package config

import (
	"strings"
	"testing"
)

func TestToolInstallHint(t *testing.T) {
	for goos, want := range map[string][]string{
		"windows": {"winget install --id " + wingetDotnet + " -e", "gh optivem environment setup", "Download: " + dotnetInstallURL},
		"darwin":  {"brew install --cask dotnet-sdk", "Download: " + dotnetInstallURL},
		"linux":   {"Install the .NET SDK: " + dotnetInstallURL},
	} {
		got := toolInstallHint(goos, "the .NET SDK", wingetDotnet, "--cask dotnet-sdk", dotnetInstallURL)
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: hint lacks %q:\n%s", goos, w, got)
			}
		}
	}
	if got := toolInstallHint("linux", "x", "w", "b", "u"); strings.Contains(got, "winget") || strings.Contains(got, "brew") {
		t.Errorf("linux hint names a package manager: %s", got)
	}
}
