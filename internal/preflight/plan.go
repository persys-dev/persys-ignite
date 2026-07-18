package preflight

import (
	"fmt"
	"os"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/persys-dev/persys-ignite/internal/config"
)

// PlanFileName is written to the current working directory by `ignite
// plan` and read from there by `ignite init`, so the two commands don't
// need to agree on any other shared location -- the ordering "cd to your
// deployment directory, run plan, then run init" is what ties them
// together.
const PlanFileName = ".ignite-plan.yaml"

// PlanFile is the persisted form of a Recommendation.
type PlanFile struct {
	GeneratedAt time.Time       `yaml:"generatedAt"`
	HostMode    config.HostMode `yaml:"hostMode"`
	Ready       bool            `yaml:"ready"`
	Reasoning   string          `yaml:"reasoning"`
}

// SavePlan writes rec to path (typically PlanFileName in the current
// directory).
func SavePlan(path string, rec Recommendation) error {
	pf := PlanFile{
		GeneratedAt: time.Now().UTC(),
		HostMode:    rec.Mode,
		Ready:       rec.Ready,
		Reasoning:   rec.Reasoning,
	}
	data, err := yaml.Marshal(pf)
	if err != nil {
		return err
	}
	header := "# Written by `ignite plan`. Read automatically by `ignite init` to pick a\n" +
		"# default spec.host.mode -- safe to delete once you've run init.\n\n"
	return os.WriteFile(path, append([]byte(header), data...), 0o640)
}

// LoadPlan reads a previously saved plan, if present. Returns (nil, nil)
// if path doesn't exist -- that's a normal, expected case (the user ran
// `ignite init` without running `ignite plan` first), not an error.
func LoadPlan(path string) (*PlanFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var pf PlanFile
	if err := yaml.Unmarshal(data, &pf); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	return &pf, nil
}
