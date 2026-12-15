// Package textdiff produces unified diffs of text files.
package textdiff

import (
	"fmt"
	"slices"
	"strings"
)

// context is the number of unchanged lines shown around each change, as in
// diff -u.
const context = 3

// maxCells bounds the size of the table the line matching uses. Generated
// files are far smaller; past the bound the whole file is shown as replaced,
// which is still a correct diff.
const maxCells = 16 << 20

type op struct {
	kind byte // ' ', '-' or '+'.
	line string
}

// Unified returns a unified diff from oldText to newText, or "" when they are
// equal. The names label the two sides in the header.
func Unified(oldName, newName, oldText, newText string) string {
	if oldText == newText {
		return ""
	}

	oldLines, newLines := splitLines(oldText), splitLines(newText)
	ops := diffLines(oldLines, newLines)

	var out strings.Builder
	fmt.Fprintf(&out, "--- %s\n+++ %s\n", oldName, newName)
	for _, h := range hunks(ops) {
		writeHunk(&out, ops, h)
	}

	return out.String()
}

// splitLines splits text into lines that keep their line endings, so that a
// missing final newline shows up as a change.
func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	return lines
}

// diffLines matches lines with a longest common subsequence. Common prefixes
// and suffixes are matched first, which keeps the table small for the typical
// change of a few lines.
func diffLines(a, b []string) []op {
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}

	var ops []op
	for _, line := range a[:prefix] {
		ops = append(ops, op{' ', line})
	}
	ops = append(ops, diffMiddle(a[prefix:len(a)-suffix], b[prefix:len(b)-suffix])...)
	for _, line := range a[len(a)-suffix:] {
		ops = append(ops, op{' ', line})
	}

	return ops
}

func diffMiddle(a, b []string) []op {
	var ops []op
	if (len(a)+1)*(len(b)+1) > maxCells {
		for _, line := range a {
			ops = append(ops, op{'-', line})
		}
		for _, line := range b {
			ops = append(ops, op{'+', line})
		}
		return ops
	}

	// lcs[i][j] is the length of the longest common subsequence of a[i:]
	// and b[j:].
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i, v := range slices.Backward(a) {
		for j := len(b) - 1; j >= 0; j-- {
			if v == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}

	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			ops = append(ops, op{' ', a[i]})
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			ops = append(ops, op{'-', a[i]})
			i++
		default:
			ops = append(ops, op{'+', b[j]})
			j++
		}
	}
	for ; i < len(a); i++ {
		ops = append(ops, op{'-', a[i]})
	}
	for ; j < len(b); j++ {
		ops = append(ops, op{'+', b[j]})
	}

	return ops
}

// hunk is a range of ops, [start, end).
type hunk struct{ start, end int }

// hunks groups changes with their context, merging groups whose context
// would overlap.
func hunks(ops []op) []hunk {
	var out []hunk
	for i, o := range ops {
		if o.kind == ' ' {
			continue
		}
		start, end := max(i-context, 0), min(i+1+context, len(ops))
		if n := len(out); n > 0 && start <= out[n-1].end {
			out[n-1].end = end
			continue
		}
		out = append(out, hunk{start, end})
	}

	return out
}

func writeHunk(out *strings.Builder, ops []op, h hunk) {
	// Line numbers are 1-based positions in each side at the hunk's start.
	oldLine, newLine := 1, 1
	for _, o := range ops[:h.start] {
		if o.kind != '+' {
			oldLine++
		}
		if o.kind != '-' {
			newLine++
		}
	}

	oldCount, newCount := 0, 0
	for _, o := range ops[h.start:h.end] {
		if o.kind != '+' {
			oldCount++
		}
		if o.kind != '-' {
			newCount++
		}
	}

	fmt.Fprintf(out, "@@ -%s +%s @@\n", hunkRange(oldLine, oldCount), hunkRange(newLine, newCount))
	for _, o := range ops[h.start:h.end] {
		out.WriteByte(o.kind)
		out.WriteString(o.line)
		if !strings.HasSuffix(o.line, "\n") {
			out.WriteString("\n\\ No newline at end of file\n")
		}
	}
}

// hunkRange formats a range like diff -u: an empty range names the line
// before it.
func hunkRange(start, count int) string {
	switch count {
	case 0:
		return fmt.Sprintf("%d,0", start-1)
	case 1:
		return fmt.Sprintf("%d", start)
	default:
		return fmt.Sprintf("%d,%d", start, count)
	}
}
