package actions

import "testing"

func TestExternalSystemNamesFromChangedPaths_LowercasesFolderName(t *testing.T) {
	root := "system-test/dotnet/Driver.Port/External"
	changed := root + "/JsonPlaceholder/IJsonPlaceholderDriver.cs\n" + root + "/erp/ErpDriver.java\n" + root + "/Shared.cs"
	got := externalSystemNamesFromChangedPaths(changed, root)
	for _, want := range []string{"jsonplaceholder", "erp"} {
		if _, ok := got[want]; !ok {
			t.Errorf("missing %q in %v", want, got)
		}
	}
	if len(got) != 2 {
		t.Errorf("want 2 names, got %v", got)
	}
}
