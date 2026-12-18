package main

import (
	"errors"
	"fmt"
	"path/filepath"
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

// githubCommentLimit is the most characters that GitHub takes in the body of
// a comment. It is kept apart from markdownBudget, so that raising the budget
// past it fails the tests.
const githubCommentLimit = 65536

// checkMarkdownSize checks that a Markdown summary keeps to its budget and
// fits in a GitHub comment. Every byte counts as a character, which is the
// most a character can be.
func checkMarkdownSize(t *testing.T, summary string) {
	t.Helper()

	if len(summary) > markdownBudget {
		t.Errorf("summary is %d bytes, over the budget of %d", len(summary), markdownBudget)
	}
	if len(summary) > githubCommentLimit {
		t.Errorf("summary is %d bytes, too long for a GitHub comment of at most %d characters", len(summary), githubCommentLimit)
	}
}

func TestPlanMarkdownBudget(t *testing.T) {
	if markdownBudget >= githubCommentLimit {
		t.Fatalf("the budget of %d is not below GitHub's limit of %d", markdownBudget, githubCommentLimit)
	}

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
		checkMarkdownSize(t, got)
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
		checkMarkdownSize(t, got)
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
		checkMarkdownSize(t, got)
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

// summaryResults is a run with every kind of change and status that the
// summaries word differently.
func summaryResults() []*runner.PlanResult {
	instance := func(env, name string) *config.Instance {
		return &config.Instance{ID: env + "/" + name, Env: env, Name: name, Dir: env + "_" + name}
	}
	result := func(env, name string, status runner.PlanStatus, c runner.PlanChanges) *runner.PlanResult {
		return &runner.PlanResult{Instance: instance(env, name), Status: status, Changes: c}
	}

	projects := result("global", "projects", runner.Planned, runner.PlanChanges{Import: 1, Change: 2})
	projects.Text = "  ~ resource\n"
	database := result("dev", "database", runner.Planned, runner.PlanChanges{
		Replace: 2, Replaced: []string{"terraform_data.r1", "terraform_data.r2"},
		Destroy: 5, Destroyed: []string{"terraform_data.a", "terraform_data.b", "terraform_data.c", "terraform_data.d", "terraform_data.e"},
	})
	database.Text = "  - resource\n"
	cache := result("dev", "cache", runner.Planned, runner.PlanChanges{Forget: 1, Forgotten: []string{"terraform_data.old"}})
	cache.Text = "  . resource\n"
	network := result("prod", "network", runner.Planned, runner.PlanChanges{Replace: 1, Replaced: []string{"terraform_data.n"}})
	network.Text = "  -/+ resource\n"
	web := result("dev", "web", runner.Planned, runner.PlanChanges{})
	web.WaitsFor = []string{"dev/cache", "dev/database"}
	api := result("dev", "api", runner.PlanFailed, runner.PlanChanges{})
	api.Err = &runner.ToolError{Instance: "dev/api", Command: "tofu plan", Err: errors.New("exit status 1")}
	prodAPI := result("prod", "api", runner.NotPlanned, runner.PlanChanges{})
	prodAPI.WaitsFor = []string{"dev/api"}

	return []*runner.PlanResult{projects, database, cache, network, web, api, prodAPI}
}

// The summaries are what people and CI jobs read after a plan, so their
// wording is compared in full.
func TestPlanSummaryText(t *testing.T) {
	var b strings.Builder
	writePlanText(&b, summaryResults(), config.Tool{Name: config.ToolOpenTofu})
	golden(t, "plan-summary.txt", b.String())
}

func TestPlanSummaryMarkdown(t *testing.T) {
	golden(t, "plan-summary.md", markdown(summaryResults()))
}

func TestPlanSummaryJSON(t *testing.T) {
	wd := t.TempDir()
	t.Chdir(wd)
	cfg := &config.Config{Tool: config.Tool{Name: config.ToolOpenTofu}, StacksDir: filepath.Join(wd, "stacks")}

	var b strings.Builder
	if err := writeJSON(&b, planSummary(cfg, summaryResults())); err != nil {
		t.Fatal(err)
	}
	golden(t, "plan-summary.json", b.String())
}

func TestFailsOnDestroy(t *testing.T) {
	tests := []struct {
		changes runner.PlanChanges
		want    bool
	}{
		{runner.PlanChanges{Add: 1, Change: 1, Forget: 1, Import: 1, Move: 1, Outputs: 1}, false},
		{runner.PlanChanges{Destroy: 1}, true},
		{runner.PlanChanges{Replace: 1}, true},
	}
	for _, tt := range tests {
		results := []*runner.PlanResult{planned("dev/quiet", runner.PlanChanges{}), planned("dev/app", tt.changes)}
		if got := failsOnDestroy(results); got != tt.want {
			t.Errorf("failsOnDestroy with %+v = %t, want %t", tt.changes, got, tt.want)
		}
	}
}

func TestCodeSpan(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"a.b", "`a.b`"},
		{"a`b", "``a`b``"},
		{"a``b", "```a``b```"},
		// A backtick at either end needs a space, or it would join the fence.
		{"`a", "`` `a ``"},
		{"a`", "`` a` ``"},
	}
	for _, tt := range tests {
		if got := codeSpan(tt.in); got != tt.want {
			t.Errorf("codeSpan(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestWaitingSentenceForOnePlan(t *testing.T) {
	got := waitingSentence(planTotals{Waiting: 1}, config.Tool{Name: config.ToolTerraform})
	want := "1 plan may change once the stack instances it needs are applied: Terraform plans each stack"
	if !strings.HasPrefix(got, want) {
		t.Errorf("waitingSentence = %q, want it to start with %q", got, want)
	}
}

// Only the failures the tool explained in its own output are left to the
// job's log.
func TestPlanSummaryFailureCauses(t *testing.T) {
	failed := func(id string, err error) *runner.PlanResult {
		return &runner.PlanResult{Instance: &config.Instance{ID: id}, Status: runner.PlanFailed, Err: err}
	}
	results := []*runner.PlanResult{
		failed("dev/tool", &runner.ToolError{Instance: "dev/tool", Command: "tofu plan", Err: errors.New("exit status 1")}),
		failed("dev/json", errors.New("stack instance dev/json: reading the plan as JSON: unexpected end of JSON input")),
	}

	var text strings.Builder
	writePlanText(&text, results, config.Tool{Name: config.ToolOpenTofu})
	for _, want := range []string{
		"  dev/tool  failed: see the output above\n",
		"  dev/json  failed: reading the plan as JSON: unexpected end of JSON input\n",
	} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("text summary lacks %q:\n%s", want, text.String())
		}
	}

	md := markdown(results)
	for _, want := range []string{
		"| `dev/tool` | failed |\n",
		"| `dev/json` | failed: `reading the plan as JSON: unexpected end of JSON input` |\n",
		"\nPlanning failed for 2 stack instances; the table says why for 1, and the job's log has the other errors.\n",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown summary lacks %q:\n%s", want, md)
		}
	}
}
