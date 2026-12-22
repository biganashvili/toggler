package conformance_test

import (
	"sort"
	"testing"

	"github.com/biganashvili/toggler/conformance"
	"github.com/biganashvili/toggler/conformance/runner"
)

func TestTheScenariosAreValidAndCoverEverySpecCase(t *testing.T) {
	scenarios, err := runner.Load(conformance.Scenarios, "scenarios")
	if err != nil {
		t.Fatal(err)
	}

	covered := map[string]bool{}
	for _, sc := range scenarios {
		covered[sc.Covers] = true
	}
	var missing []string
	for c := range runner.Cases {
		if !covered[c] {
			missing = append(missing, c+": "+runner.Cases[c])
		}
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf("no scenario covers %s", m)
	}
}
