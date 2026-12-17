package jsondiff

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestCompare(t *testing.T) {
	tests := []struct {
		name     string
		old, new string
		want     []string
	}{
		{
			name: "equal apart from formatting and key order",
			old:  `{"a": 1, "b": [true, null]}`,
			new:  "{\n  \"b\": [true, null],\n  \"a\": 1.0\n}\n",
		},
		{
			name: "changed, added and removed values",
			old:  `{"a": "x", "b": 1, "c": {"d": [1, 2]}}`,
			new:  `{"a": "y", "c": {"d": [1]}, "e": null}`,
			want: []string{
				`/a: "x" became "y"`,
				`/b: removed 1`,
				`/c/d/1: removed 2`,
				`/e: added null`,
			},
		},
		{
			name: "type change",
			old:  `{"a": {"b": 1}}`,
			new:  `{"a": [1]}`,
			want: []string{`/a: {"b":1} became [1]`},
		},
		{
			name: "escaped keys",
			old:  `{"a/b": {"c~d": 1}}`,
			new:  `{"a/b": {"c~d": 2}}`,
			want: []string{`/a~1b/c~0d: 1 became 2`},
		},
		{
			name: "numbers that differ beyond the precision of a float",
			old:  `{"a": 12345678901234567890123, "b": 0.1000000000000000000001, "c": 1e2}`,
			new:  `{"a": 12345678901234567890124, "b": 0.1, "c": 100.0}`,
			want: []string{
				`/a: 12345678901234567890123 became 12345678901234567890124`,
				`/b: 0.1000000000000000000001 became 0.1`,
			},
		},
		{
			name: "whole document",
			old:  `1`,
			new:  `"1"`,
			want: []string{`: 1 became "1"`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diffs, err := Compare([]byte(tt.old), []byte(tt.new))
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, d := range diffs {
				got = append(got, d.String())
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("Compare (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCompareInvalid(t *testing.T) {
	for _, doc := range []string{`{`, `{"a": 1} {"b": 2}`, `{"a": 1} x`} {
		if _, err := Compare([]byte(doc), []byte(`{"a": 1}`)); err == nil {
			t.Errorf("Compare(%s) returned no error", doc)
		}
	}
	if _, err := Compare([]byte("{\"a\": 1}\n"), []byte(`{"a": 1}`)); err != nil {
		t.Errorf("a trailing newline is not an error: %v", err)
	}
}
