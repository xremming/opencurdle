package main

import (
	"errors"
	"fmt"
	"html"
	"io"
	"slices"
	"strings"

	"github.com/xremming/opencurdle/internal/config"
	"github.com/xremming/opencurdle/internal/runner"
)

// summaryFormats are the values of plan's --summary flag.
var summaryFormats = []string{"text", "json", "markdown"}

// maxAddresses caps the addresses named on one line of the text summary.
const maxAddresses = 3

// markdownBudget keeps a Markdown summary below GitHub's limit of 65536
// characters for a comment, with room for text a CI job adds around it.
const markdownBudget = 60000

// markdownReserve is the part of markdownBudget kept for the sentences and
// notes that end a Markdown summary, whose length does not depend on the
// plans.
const markdownReserve = 2000

// maxRiskAddresses caps the replaced or destroyed resources of one instance
// that the Markdown summary lists, one per line.
const maxRiskAddresses = 10

type planTotals struct {
	runner.PlanChanges

	// Changed counts the instances whose plan changes anything, Risky those
	// that destroy or replace resources, and Waiting those whose plan may
	// change once the instances they need are applied.
	Changed, Risky, Failed, NotPlanned, Waiting int
}

func totalPlans(results []*runner.PlanResult) planTotals {
	var t planTotals
	for _, r := range results {
		c := r.Changes
		t.Add += c.Add
		t.Change += c.Change
		t.Replace += c.Replace
		t.Destroy += c.Destroy
		t.Forget += c.Forget
		t.Import += c.Import
		t.Move += c.Move
		t.Outputs += c.Outputs
		switch r.Status {
		case runner.PlanFailed:
			t.Failed++
		case runner.NotPlanned:
			t.NotPlanned++
		}
		if c.Any() {
			t.Changed++
		}
		if c.Destroy+c.Replace > 0 {
			t.Risky++
		}
		if len(r.WaitsFor) > 0 {
			t.Waiting++
		}
	}

	return t
}

// describeChanges writes what a plan does, such as "2 to add, 1 to destroy".
// Destroyed, replaced and forgotten resources are named, up to maxAddresses
// each, since they are what a reviewer has to look at.
func describeChanges(c runner.PlanChanges, code bool) string {
	named := func(n int, verb string, addresses []string) string {
		text := fmt.Sprintf("%d to %s", n, verb)
		if len(addresses) == 0 {
			return text
		}
		shown := addresses
		if len(shown) > maxAddresses {
			shown = shown[:maxAddresses]
		}
		quoted := make([]string, len(shown))
		for i, a := range shown {
			quoted[i] = a
			if code {
				quoted[i] = codeSpan(a)
			}
		}
		list := strings.Join(quoted, ", ")
		if more := len(addresses) - len(shown); more > 0 {
			list += fmt.Sprintf(" and %d more", more)
		}
		return text + " (" + list + ")"
	}

	var parts []string
	if c.Import > 0 {
		parts = append(parts, fmt.Sprintf("%d to import", c.Import))
	}
	if c.Add > 0 {
		parts = append(parts, fmt.Sprintf("%d to add", c.Add))
	}
	if c.Change > 0 {
		parts = append(parts, fmt.Sprintf("%d to change", c.Change))
	}
	if c.Move > 0 {
		parts = append(parts, fmt.Sprintf("%d to move", c.Move))
	}
	if c.Replace > 0 {
		parts = append(parts, named(c.Replace, "replace", c.Replaced))
	}
	if c.Destroy > 0 {
		parts = append(parts, named(c.Destroy, "destroy", c.Destroyed))
	}
	if c.Forget > 0 {
		parts = append(parts, named(c.Forget, "forget", c.Forgotten))
	}
	if c.Outputs > 0 {
		noun := "outputs"
		if c.Outputs == 1 {
			noun = "output"
		}
		parts = append(parts, fmt.Sprintf("%d %s to change", c.Outputs, noun))
	}
	if len(parts) == 0 {
		return "no changes"
	}

	return strings.Join(parts, ", ")
}

// riskSentence sums up destroys and replacements, or says there are none.
func riskSentence(t planTotals) string {
	if t.Risky == 0 {
		return "No resources are destroyed or replaced."
	}

	var parts []string
	if t.Destroy > 0 {
		parts = append(parts, pluralWord(t.Destroy, "destroy", "destroys"))
	}
	if t.Replace > 0 {
		parts = append(parts, pluralWord(t.Replace, "replacement", "replacements"))
	}

	return fmt.Sprintf("Found %s in %s.", strings.Join(parts, " and "), plural(t.Risky, "stack instance"))
}

// waitingSentence explains why some plans are not final.
func waitingSentence(t planTotals, tool config.Tool) string {
	subject := fmt.Sprintf("%d plans", t.Waiting)
	need := "they need"
	if t.Waiting == 1 {
		subject, need = "1 plan", "it needs"
	}

	return fmt.Sprintf("%s may change once the stack instances %s are applied: %s plans each stack against the current state of the stacks it needs, which does not include their planned changes yet. Apply them first and plan again to see the final changes.",
		subject, need, tool.DisplayName())
}

func pluralWord(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}

	return fmt.Sprintf("%d %s", n, many)
}

func writePlanText(w io.Writer, results []*runner.PlanResult, tool config.Tool) {
	width := 0
	for _, r := range results {
		width = max(width, len(r.Instance.ID))
	}

	var b strings.Builder
	fmt.Fprintf(&b, "\nPlan summary for %s:\n", plural(len(results), "stack instance"))
	if len(results) > 0 {
		b.WriteString("\n")
	}
	for _, r := range results {
		var status string
		switch r.Status {
		case runner.Planned:
			status = describeChanges(r.Changes, false)
		case runner.PlanFailed:
			status = "failed: see the output above"
			if cause := failureCause(r); cause != "" {
				status = "failed: " + cause
			}
		case runner.NotPlanned:
			status = "not planned"
		}
		fmt.Fprintf(&b, "  %-*s  %s\n", width, r.Instance.ID, status)
		if len(r.WaitsFor) > 0 {
			fmt.Fprintf(&b, "  %-*s  may change once %s %s applied\n", width, "", joinWords(r.WaitsFor), isAre(len(r.WaitsFor)))
		}
	}

	t := totalPlans(results)
	b.WriteString("\n" + riskSentence(t) + "\n")
	if t.Waiting > 0 {
		b.WriteString(waitingSentence(t, tool) + "\n")
	}

	_, _ = io.WriteString(w, b.String())
}

// failureCause says why planning an instance failed, or returns "" when
// the output of the run says it: OpenTofu explains its own failures, but an
// error of OpenCurdle's, such as a plan whose JSON it cannot read, appears
// nowhere else.
func failureCause(r *runner.PlanResult) string {
	if r.Err == nil {
		return ""
	}
	if _, ok := errors.AsType[*runner.ToolError](r.Err); ok {
		return ""
	}

	return strings.TrimPrefix(r.Err.Error(), "stack instance "+r.Instance.ID+": ")
}

func isAre(n int) string {
	if n == 1 {
		return "is"
	}

	return "are"
}

type planSummaryJSON struct {
	Tool      toolJSON           `json:"tool"`
	Instances []planInstanceJSON `json:"instances"`
	Totals    planTotalsJSON     `json:"totals"`
}

type planInstanceJSON struct {
	ID        string          `json:"id"`
	Env       string          `json:"env"`
	Stack     string          `json:"stack"`
	Dir       string          `json:"dir"`
	Status    string          `json:"status"`
	Changes   planChangesJSON `json:"changes"`
	Replaced  []string        `json:"replaced"`
	Destroyed []string        `json:"destroyed"`
	Forgotten []string        `json:"forgotten"`
	WaitsFor  []string        `json:"waits_for"`
	Error     string          `json:"error,omitempty"`
}

type planChangesJSON struct {
	Add     int `json:"add"`
	Change  int `json:"change"`
	Replace int `json:"replace"`
	Destroy int `json:"destroy"`
	Forget  int `json:"forget"`
	Import  int `json:"import"`
	Move    int `json:"move"`
	Outputs int `json:"outputs"`
}

type planTotalsJSON struct {
	planChangesJSON

	Instances  int `json:"instances"`
	Changed    int `json:"changed"`
	Failed     int `json:"failed"`
	NotPlanned int `json:"not_planned"`
	Waiting    int `json:"waiting"`
}

func changesJSON(c runner.PlanChanges) planChangesJSON {
	return planChangesJSON{
		Add: c.Add, Change: c.Change, Replace: c.Replace, Destroy: c.Destroy,
		Forget: c.Forget, Import: c.Import, Move: c.Move, Outputs: c.Outputs,
	}
}

func planSummary(cfg *config.Config, results []*runner.PlanResult) planSummaryJSON {
	out := planSummaryJSON{Tool: toolJSONOf(cfg.Tool), Instances: []planInstanceJSON{}}
	for _, r := range results {
		entry := planInstanceJSON{
			ID:        r.Instance.ID,
			Env:       r.Instance.Env,
			Stack:     r.Instance.Name,
			Dir:       stackPath(cfg, r.Instance.Dir),
			Status:    string(r.Status),
			Changes:   changesJSON(r.Changes),
			Replaced:  orEmpty(r.Changes.Replaced),
			Destroyed: orEmpty(r.Changes.Destroyed),
			Forgotten: orEmpty(r.Changes.Forgotten),
			WaitsFor:  orEmpty(r.WaitsFor),
		}
		if r.Err != nil {
			entry.Error = capitalize(r.Err.Error()) + "."
		}
		out.Instances = append(out.Instances, entry)
	}

	t := totalPlans(results)
	out.Totals = planTotalsJSON{
		planChangesJSON: changesJSON(t.PlanChanges),
		Instances:       len(results),
		Changed:         t.Changed,
		Failed:          t.Failed,
		NotPlanned:      t.NotPlanned,
		Waiting:         t.Waiting,
	}

	return out
}

func writePlanMarkdown(w io.Writer, results []*runner.PlanResult, tool config.Tool) {
	t := totalPlans(results)

	var b strings.Builder
	// fits reports whether text still fits in the budget, keeping room for
	// the sentences and notes that follow, which are short. Whatever does
	// not fit is counted and left to the job's log, so that the comment is
	// never too long to post.
	fits := func(text string) bool {
		return b.Len()+len(text) <= markdownBudget-markdownReserve
	}

	fmt.Fprintf(&b, "### %s plan\n\n", tool.DisplayName())
	// A table without rows would show only its header.
	if len(results) == 0 {
		b.WriteString("No stack instances were planned.\n")
	} else {
		b.WriteString("| Stack instance | Changes |\n| --- | --- |\n")
	}
	var rowsLeft int
	for _, r := range results {
		row := markdownRow(r)
		if rowsLeft > 0 || !fits(row) {
			rowsLeft++
			continue
		}
		b.WriteString(row)
	}
	if rowsLeft > 0 {
		fmt.Fprintf(&b, "\n%s %s left out of the table to keep this short enough for a comment; the job's log has them.\n", plural(rowsLeft, "more stack instance"), isAre(rowsLeft))
	}

	b.WriteString("\n" + riskSentence(t) + "\n")
	if t.Risky > 0 {
		b.WriteString("\n")
		var risksLeft int
		for _, r := range results {
			for _, line := range riskLines(r) {
				if risksLeft > 0 || !fits(line) {
					risksLeft++
					continue
				}
				b.WriteString(line)
			}
		}
		if risksLeft > 0 {
			fmt.Fprintf(&b, "\n%s about destroyed and replaced resources %s left out to keep this short enough for a comment; the job's log has them.\n", plural(risksLeft, "more line"), isAre(risksLeft))
		}
	}
	if t.Waiting > 0 {
		b.WriteString("\n> " + waitingSentence(t, tool) + "\n")
	}
	if t.Failed > 0 {
		explained := 0
		for _, r := range results {
			if r.Status == runner.PlanFailed && failureCause(r) != "" {
				explained++
			}
		}
		switch explained {
		case 0:
			fmt.Fprintf(&b, "\nPlanning failed for %s; the job's log has the errors.\n", plural(t.Failed, "stack instance"))
		case t.Failed:
			fmt.Fprintf(&b, "\nPlanning failed for %s; the table says why.\n", plural(t.Failed, "stack instance"))
		default:
			fmt.Fprintf(&b, "\nPlanning failed for %s; the table says why for %d, and the job's log has the other errors.\n", plural(t.Failed, "stack instance"), explained)
		}
	}

	// The full plans of the instances with changes follow, collapsed, as
	// long as they fit in one comment.
	var left int
	for _, r := range results {
		if r.Status != runner.Planned || !r.Changes.Any() {
			continue
		}
		section := planSection(r)
		if !fits(section) {
			left++
			continue
		}
		b.WriteString(section)
	}
	if left > 0 {
		fmt.Fprintf(&b, "\nThe plans of %s are left out to keep this short enough for a comment; the job's log has them.\n", plural(left, "more stack instance"))
	}

	_, _ = io.WriteString(w, b.String())
}

// markdownRow writes an instance's row of the Markdown summary's table.
func markdownRow(r *runner.PlanResult) string {
	var status string
	switch r.Status {
	case runner.Planned:
		status = describeChanges(r.Changes, true)
		if r.Changes.Destroy+r.Changes.Replace > 0 {
			status = "**" + status + "**"
		}
	case runner.PlanFailed:
		status = "failed"
		if cause := failureCause(r); cause != "" {
			// A table cell holds one line.
			status += ": " + codeSpan(strings.Join(strings.Fields(cause), " "))
		}
	case runner.NotPlanned:
		status = "not planned"
	}
	if len(r.WaitsFor) > 0 {
		waits := make([]string, len(r.WaitsFor))
		for i, id := range r.WaitsFor {
			waits[i] = codeSpan(id)
		}
		status += fmt.Sprintf("; may change once %s %s applied", joinWords(waits), isAre(len(waits)))
	}

	return fmt.Sprintf("| %s | %s |\n", codeSpan(r.Instance.ID), escapeCell(status))
}

// riskLines lists the resources an instance replaces and destroys, one line
// each, up to maxRiskAddresses of each kind and a line that counts the
// rest, so that one stack that replaces thousands of resources cannot crowd
// out the others.
func riskLines(r *runner.PlanResult) []string {
	var lines []string
	for _, kind := range []struct {
		verb      string
		addresses []string
	}{
		{"replaces", r.Changes.Replaced},
		{"destroys", r.Changes.Destroyed},
	} {
		shown := kind.addresses[:min(len(kind.addresses), maxRiskAddresses)]
		for _, a := range shown {
			lines = append(lines, fmt.Sprintf("- %s %s %s\n", codeSpan(r.Instance.ID), kind.verb, codeSpan(a)))
		}
		if more := len(kind.addresses) - len(shown); more > 0 {
			lines = append(lines, fmt.Sprintf("- %s %s %s\n", codeSpan(r.Instance.ID), kind.verb, plural(more, "more resource")))
		}
	}

	return lines
}

// planSection writes an instance's full plan as a collapsed section.
func planSection(r *runner.PlanResult) string {
	text := strings.Trim(r.Text, "\n")
	fence := strings.Repeat("`", max(3, longestRun(text, '`')+1))

	// The summary line is HTML, where an address such as a["<x>"] would
	// otherwise be read as a tag.
	var b strings.Builder
	fmt.Fprintf(&b, "\n<details>\n<summary><code>%s</code>: %s</summary>\n\n", html.EscapeString(r.Instance.ID), html.EscapeString(describeChanges(r.Changes, false)))
	fmt.Fprintf(&b, "%stext\n%s\n%s\n\n</details>\n", fence, text, fence)

	return b.String()
}

func longestRun(s string, c byte) int {
	longest, run := 0, 0
	for i := range len(s) {
		if s[i] == c {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}

	return longest
}

// codeSpan writes s as inline code, with enough backticks around it that
// backticks inside it do not end it.
func codeSpan(s string) string {
	fence := strings.Repeat("`", longestRun(s, '`')+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		return fence + " " + s + " " + fence
	}

	return fence + s + fence
}

// escapeCell keeps a pipe inside a resource address from ending a table
// cell.
func escapeCell(s string) string {
	return strings.ReplaceAll(s, "|", `\|`)
}

// failsOnDestroy reports whether any plan destroys or replaces a resource.
func failsOnDestroy(results []*runner.PlanResult) bool {
	return slices.ContainsFunc(results, func(r *runner.PlanResult) bool {
		return r.Changes.Destroy+r.Changes.Replace > 0
	})
}
