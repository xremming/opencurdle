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
	if _, err := Compare([]byte(`{`), []byte(`{}`)); err == nil {
		t.Error("expected an error for invalid JSON")
	}
}
