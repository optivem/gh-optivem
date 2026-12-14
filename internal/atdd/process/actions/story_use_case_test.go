package actions

import "testing"

func TestStoryUseCase(t *testing.T) {
	cases := map[string]string{
		"## Description\n\nx\n\n## Acceptance Criteria\n\n@UC-012.3 @UC-012\nScenario: a\n  Given b\n": "UC-012",
		"## Description\n\nx\n\n## Acceptance Criteria\n\nScenario: a\n  Given b\n":                    "",
		"## Description\n\n@UC-007\n": "",
	}
	for body, want := range cases {
		if got := StoryUseCase(body); got != want {
			t.Errorf("StoryUseCase(%q) = %q, want %q", body, got, want)
		}
	}
}
