package main

import (
	"strings"
	"testing"

	"github.com/xremming/opencurdle/internal/config"
	"github.com/xremming/opencurdle/internal/runner"
)

func planned(id string, c runner.PlanChanges) *runner.PlanResult {
	return &runner.PlanResult{Instance: &config.Instance{ID: id}, Status: runner.Planned, Changes: c}
}

func TestDescribeChanges(t *testing.T) {
	tests := []struct {
		changes runner.PlanChanges
		want    string
	}{
		{runner.PlanChanges{}, "no changes"},
		{runner.PlanChanges{Move: 1}, "1 to move"},
		{runner.PlanChanges{Import: 1, Add: 2, Change: 1, Move: 3, Outputs: 1}, "1 to import, 2 to add, 1 to change, 3 to move, 1 output to change"},
		{
			runner.PlanChanges{Destroy: 5, Destroyed: []string{"a", "b", "c", "d", "e"}},
			"5 to destroy (a, b, c and 2 more)",
		},
	}
	for _, tt := range tests {
		if got := describeChanges(tt.changes, false); got != tt.want {
			t.Errorf("describeChanges(%+v) = %q, want %q", tt.changes, got, tt.want)
		}
	}
}

func TestPlanSummariesCountMoves(t *testing.T) {
	results := []*runner.PlanResult{
		planned("dev/moved", runner.PlanChanges{Move: 2}),
		planned("dev/quiet", runner.PlanChanges{}),
	}

	var text strings.Builder
	writePlanText(&text, results, config.Tool{Name: config.ToolOpenTofu})
	if !strings.Contains(text.String(), "  dev/moved  2 to move\n") {
		t.Errorf("text summary does not count the moves:\n%s", text.String())
	}

	summary := planSummary(&config.Config{Tool: config.Tool{Name: config.ToolOpenTofu}}, results)
	if summary.Instances[0].Changes.Move != 2 || summary.Totals.Move != 2 || summary.Totals.Changed != 1 {
		t.Errorf("JSON summary does not count the moves: %+v", summary)
	}

	// A plan that only moves resources has changes, so its plan is shown.
	var md strings.Builder
	writePlanMarkdown(&md, results, config.Tool{Name: config.ToolOpenTofu})
	for _, want := range []string{"| `dev/moved` | 2 to move |", "<summary><code>dev/moved</code>: 2 to move</summary>"} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("Markdown summary lacks %q:\n%s", want, md.String())
		}
	}
}
