package textdiff

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestUnified(t *testing.T) {
	tests := []struct {
		name     string
		old, new string
		want     string
	}{
		{name: "equal", old: "a\nb\n", new: "a\nb\n", want: ""},
		{
			name: "changed line",
			old:  "1\n2\n3\n4\n5\n6\n7\n8\n9\n",
			new:  "1\n2\n3\n4\nfive\n6\n7\n8\n9\n",
			want: "--- old\n+++ new\n@@ -2,7 +2,7 @@\n 2\n 3\n 4\n-5\n+five\n 6\n 7\n 8\n",
		},
		{
			name: "new file",
			old:  "",
			new:  "a\nb\n",
			want: "--- old\n+++ new\n@@ -0,0 +1,2 @@\n+a\n+b\n",
		},
		{
			name: "deleted file",
			old:  "a\n",
			new:  "",
			want: "--- old\n+++ new\n@@ -1 +0,0 @@\n-a\n",
		},
		{
			name: "missing final newline",
			old:  "a\nb",
			new:  "a\nb\n",
			want: "--- old\n+++ new\n@@ -1,2 +1,2 @@\n a\n-b\n\\ No newline at end of file\n+b\n",
		},
		{
			name: "separate hunks",
			old:  "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n",
			new:  "one\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\ntwelve\n",
			want: "--- old\n+++ new\n@@ -1,4 +1,4 @@\n-1\n+one\n 2\n 3\n 4\n@@ -9,4 +9,4 @@\n 9\n 10\n 11\n-12\n+twelve\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Unified("old", "new", tt.old, tt.new)
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("Unified (-want +got):\n%s", diff)
			}
		})
	}
}

// TestUnifiedRoundTrip applies the diff's lines back and checks that both
// sides are reconstructed, for inputs whose changes interleave.
func TestUnifiedRoundTrip(t *testing.T) {
	before := "a\nb\nc\nd\ne\nf\ng\nh\n"
	after := "a\nx\nc\ne\ny\nf\nh\nz\n"

	ops := diffLines(splitLines(before), splitLines(after))
	var gotOld, gotNew strings.Builder
	for _, o := range ops {
		if o.kind != '+' {
			gotOld.WriteString(o.line)
		}
		if o.kind != '-' {
			gotNew.WriteString(o.line)
		}
	}
	if gotOld.String() != before || gotNew.String() != after {
		t.Errorf("round trip gave old %q and new %q", gotOld.String(), gotNew.String())
	}
}

// The line matching's table takes at most 16 MiB, and none at all when the
// two sides share no line, as when every line ending of a file changes.
func TestUnifiedMemory(t *testing.T) {
	lines := func(n int, format string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf(format, i)
		}
		return out
	}
	reversed := func(s []string) []string {
		slices.Reverse(s)
		return s
	}

	tests := []struct {
		name          string
		before, after []string
		maxBytes      uint64
	}{
		{
			// A table for 1000 lines on each side would take 4 MiB.
			name:     "changed line endings",
			before:   lines(1000, "line %d\r\n"),
			after:    lines(1000, "line %d\n"),
			maxBytes: 1 << 20,
		},
		{
			name:     "reordered lines past the bound",
			before:   lines(3000, "line %d\n"),
			after:    reversed(lines(3000, "line %d\n")),
			maxBytes: 16 << 20,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, after := strings.Join(tt.before, ""), strings.Join(tt.after, "")

			var stats runtime.MemStats
			runtime.ReadMemStats(&stats)
			allocated := stats.TotalAlloc
			diff := Unified("a", "b", before, after)
			runtime.ReadMemStats(&stats)

			if got := stats.TotalAlloc - allocated; got > tt.maxBytes {
				t.Errorf("the diff allocated %d KiB, want at most %d KiB", got>>10, tt.maxBytes>>10)
			}
			n := len(tt.before)
			if want := fmt.Sprintf("@@ -1,%d +1,%d @@\n-%s", n, n, tt.before[0]); !strings.HasPrefix(diff, "--- a\n+++ b\n"+want) {
				t.Errorf("the diff does not replace every line:\n%.200s", diff)
			}
		})
	}
}
