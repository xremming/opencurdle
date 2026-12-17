package main

import (
	"fmt"
	"regexp"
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

func markdown(results []*runner.PlanResult) string {
	var b strings.Builder
	writePlanMarkdown(&b, results, config.Tool{Name: config.ToolOpenTofu})

	return b.String()
}

func TestPlanMarkdownBudget(t *testing.T) {
	addresses := func(n int) []string {
		list := make([]string, n)
		for i := range list {
			list[i] = fmt.Sprintf(`google_project_iam_member.members["user-%d@example.com"]`, i)
		}
		return list
	}

	t.Run("plans", func(t *testing.T) {
		var results []*runner.PlanResult
		for i := range 700 {
			r := planned(fmt.Sprintf("dev/app%d", i), runner.PlanChanges{Add: 1})
			r.Text = strings.Repeat("  + resource\n", 80)
			results = append(results, r)
		}
		got := markdown(results)
		if len(got) > markdownBudget {
			t.Errorf("summary is %d bytes, over the budget of %d", len(got), markdownBudget)
		}
		// Every row fits; only plans are left out.
		if !strings.Contains(got, "| `dev/app699` | 1 to add |") || strings.Contains(got, "left out of the table") {
			t.Error("rows of the table are missing")
		}
		if !regexp.MustCompile(`\nThe plans of \d+ more stack instances are left out`).MatchString(got) {
			t.Errorf("no note about the plans left out:\n%s", got[len(got)-500:])
		}
	})

	t.Run("risks", func(t *testing.T) {
		big := planned("dev/big", runner.PlanChanges{Replace: 2000, Replaced: addresses(2000)})
		small := planned("dev/small", runner.PlanChanges{Destroy: 1, Destroyed: []string{"terraform_data.old"}})
		got := markdown([]*runner.PlanResult{big, small})
		if len(got) > markdownBudget {
			t.Errorf("summary is %d bytes, over the budget of %d", len(got), markdownBudget)
		}
		lines := strings.Count(got, "- `dev/big` replaces `")
		if lines != maxRiskAddresses {
			t.Errorf("%d replaced resources are listed, want %d", lines, maxRiskAddresses)
		}
		for _, want := range []string{
			"- `dev/big` replaces 1990 more resources\n",
			// The other instance's risks are not crowded out.
			"- `dev/small` destroys `terraform_data.old`\n",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("summary lacks %q", want)
			}
		}
	})

	t.Run("instances", func(t *testing.T) {
		var results []*runner.PlanResult
		for i := range 3000 {
			r := planned(fmt.Sprintf("dev/stack-with-a-long-name-%d", i), runner.PlanChanges{Replace: 4, Replaced: addresses(4)})
			r.Text = "  -/+ resource\n"
			results = append(results, r)
		}
		got := markdown(results)
		if len(got) > markdownBudget {
			t.Errorf("summary is %d bytes, over the budget of %d", len(got), markdownBudget)
		}
		for _, want := range []*regexp.Regexp{
			regexp.MustCompile("\n\\| `dev/stack-with-a-long-name-0` \\| \\*\\*4 to replace"),
			regexp.MustCompile(`\n\d+ more stack instances are left out of the table`),
			regexp.MustCompile(`\nFound 12000 replacements in 3000 stack instances\.\n`),
			regexp.MustCompile(`\nThe plans of 3000 more stack instances are left out`),
		} {
			if !want.MatchString(got) {
				t.Errorf("summary does not match %s", want)
			}
		}
	})
}

func TestPlanMarkdownEscaping(t *testing.T) {
	const odd = "a.b[\"x`y|<z>&\"]"
	r := planned("dev/app", runner.PlanChanges{Replace: 1, Replaced: []string{odd}})
	r.Text = "```\nplan text with a fence\n```"
	got := markdown([]*runner.PlanResult{r})

	for _, want := range []string{
		// A backtick in an address does not end its code span, and a pipe
		// does not end the table cell.
		"| `dev/app` | **1 to replace (``a.b[\"x`y\\|<z>&\"]``)** |\n",
		"- `dev/app` replaces ``a.b[\"x`y|<z>&\"]``\n",
		// The summary line is HTML.
		"<summary><code>dev/app</code>: 1 to replace (a.b[&#34;x`y|&lt;z&gt;&amp;&#34;])</summary>\n",
		// The plan's own fences do not end the block.
		"\n````text\n```\nplan text with a fence\n```\n````\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
}
