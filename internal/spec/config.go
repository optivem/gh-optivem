package spec

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// DefaultSpecDir and DefaultThreshold are the spec: section defaults.
const (
	DefaultSpecDir   = "docs/use-cases"
	DefaultThreshold = 100.0
)

// criteriaAtGreen values: what happens to a story's criteria once its tests
// are green.
const (
	CriteriaDelete = "delete"
	CriteriaKeep   = "keep"
)

const dateLayout = "2006-01-02"

// StringList decodes either a single string or a list of strings.
type StringList []string

// UnmarshalYAML accepts a scalar or a sequence.
func (s *StringList) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		var v string
		if err := n.Decode(&v); err != nil {
			return err
		}
		*s = StringList{v}
		return nil
	case yaml.SequenceNode:
		var v []string
		if err := n.Decode(&v); err != nil {
			return err
		}
		*s = v
		return nil
	}
	return fmt.Errorf("line %d: expected a string or a list of strings", n.Line)
}

// Waiver is a time-boxed exception for one criterion.
type Waiver struct {
	ID       string `yaml:"id" json:"id"`
	Reason   string `yaml:"reason" json:"reason"`
	Approver string `yaml:"approver" json:"approver"`
	Until    string `yaml:"until" json:"until"`
}

// Expired reports whether the waiver no longer applies at now. The waiver is
// valid through its Until date inclusive.
func (w Waiver) Expired(now time.Time) bool {
	until, err := time.Parse(dateLayout, w.Until)
	if err != nil {
		return true
	}
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	return today.After(until)
}

// Config is the spec gate's criteria settings: the spec: section of the
// gh-optivem config. The JUnit results path is derived from the same config's
// system-test lang and path (ResultsFromProjectFile).
type Config struct {
	SpecDir   string     `yaml:"specDir"`
	Threshold *float64   `yaml:"threshold"`
	Waivers   []Waiver   `yaml:"waivers"`
	Exclude   StringList `yaml:"exclude"`
	Flags     StringList `yaml:"flags"`
	// CriteriaAtGreen is "delete" (default) or "keep": whether the ATDD run
	// deletes a story's criteria from the use cases once its tests are green.
	CriteriaAtGreen string `yaml:"criteriaAtGreen"`
	// Configured is true when the gh-optivem config has a spec: section;
	// without one every setting is its default.
	Configured bool `yaml:"-"`
}

// ThresholdValue returns the configured threshold or the default (100).
func (c Config) ThresholdValue() float64 {
	if c.Threshold == nil {
		return DefaultThreshold
	}
	return *c.Threshold
}

// ParseConfig parses the content of a spec: section, applies defaults and
// validates it.
// Unknown keys are rejected so that typos are not silently ignored.
func ParseConfig(data []byte) (Config, error) {
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("parse the spec: section: %w", err)
	}
	if c.SpecDir == "" {
		c.SpecDir = DefaultSpecDir
	}
	switch c.CriteriaAtGreen {
	case "":
		c.CriteriaAtGreen = CriteriaDelete
	case CriteriaDelete, CriteriaKeep:
	default:
		return Config{}, fmt.Errorf("spec: criteriaAtGreen %q must be one of: %s, %s", c.CriteriaAtGreen, CriteriaDelete, CriteriaKeep)
	}
	if c.Threshold != nil && (*c.Threshold < 0 || *c.Threshold > 100) {
		return Config{}, fmt.Errorf("spec: threshold %v must be between 0 and 100", *c.Threshold)
	}
	if err := validateWaivers(c.Waivers); err != nil {
		return Config{}, err
	}
	return c, nil
}

// validateWaivers checks each waiver is complete, has a valid date and a unique id.
func validateWaivers(waivers []Waiver) error {
	seen := map[string]bool{}
	for i, w := range waivers {
		required := []struct{ name, value string }{
			{"id", w.ID}, {"reason", w.Reason}, {"approver", w.Approver}, {"until", w.Until},
		}
		for _, f := range required {
			if f.value == "" {
				return fmt.Errorf("spec: waivers[%d] is missing %s", i, f.name)
			}
		}
		if _, err := time.Parse(dateLayout, w.Until); err != nil {
			return fmt.Errorf("spec: waivers[%d] (%s) has invalid until %q (expected YYYY-MM-DD)", i, w.ID, w.Until)
		}
		if seen[w.ID] {
			return fmt.Errorf("spec: duplicate waiver for %s", w.ID)
		}
		seen[w.ID] = true
	}
	return nil
}

// LoadConfig reads the spec: section of the gh-optivem config file (the
// config named with -c / GH_OPTIVEM_CONFIG, or gh-optivem.yaml). A config
// with no spec: section gives the defaults. A missing file is an error that
// wraps fs.ErrNotExist.
func LoadConfig(file string) (Config, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return Config{}, fmt.Errorf("read %s: %w", file, err)
	}
	c, err := ParseProjectConfig(data)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", file, err)
	}
	return c, nil
}

// ParseProjectConfig parses the spec: section of gh-optivem config content.
// Only that section is read; the rest of the config is not validated here.
func ParseProjectConfig(data []byte) (Config, error) {
	var doc struct {
		Spec yaml.Node `yaml:"spec"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return Config{}, fmt.Errorf("parse: %w", err)
	}
	return ParseSection(&doc.Spec)
}

// ParseSection parses a decoded spec: section; nil or a zero node (no
// section) or an empty one gives the defaults.
func ParseSection(n *yaml.Node) (Config, error) {
	if n == nil || n.Kind == 0 || (n.Kind == yaml.ScalarNode && n.Tag == "!!null") {
		return ParseConfig(nil)
	}
	data, err := yaml.Marshal(n)
	if err != nil {
		return Config{}, fmt.Errorf("parse the spec: section: %w", err)
	}
	c, err := ParseConfig(data)
	if err != nil {
		return Config{}, err
	}
	c.Configured = true
	return c, nil
}
