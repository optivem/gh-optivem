package projectconfig

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestCodeReview_Defaults(t *testing.T) {
	c := CodeReview{}
	if c.StoriesOrDefault() != 5 || c.LinesOrDefault() != 500 || c.DaysOrDefault() != 14 {
		t.Errorf("defaults = %d/%d/%d, want 5/500/14", c.StoriesOrDefault(), c.LinesOrDefault(), c.DaysOrDefault())
	}
	c = CodeReview{Stories: 2, Lines: 100, Days: 7}
	if c.StoriesOrDefault() != 2 || c.LinesOrDefault() != 100 || c.DaysOrDefault() != 7 {
		t.Errorf("set = %d/%d/%d, want 2/100/7", c.StoriesOrDefault(), c.LinesOrDefault(), c.DaysOrDefault())
	}
}

func TestCodeReview_ValidateRejectsNegatives(t *testing.T) {
	for _, cr := range []CodeReview{{Stories: -1}, {Lines: -1}, {Days: -1}} {
		c := &Config{CodeReview: cr}
		err := c.validateCodeReview()
		if err == nil || !strings.Contains(err.Error(), "code-review.") {
			t.Errorf("%+v: err = %v, want a code-review.* error", cr, err)
		}
	}
	if err := (&Config{}).validateCodeReview(); err != nil {
		t.Errorf("absent code-review: block: %v", err)
	}
}

func TestCodeReview_ParsesFromYAML(t *testing.T) {
	var c Config
	dec := yaml.NewDecoder(strings.NewReader("code-review:\n  stories: 3\n  lines: 200\n  days: 7\n"))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if c.CodeReview != (CodeReview{Stories: 3, Lines: 200, Days: 7}) {
		t.Errorf("CodeReview = %+v", c.CodeReview)
	}
}
