package e2e

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCondition(t *testing.T) {
	tofu := &variant{tool: "tofu", version: []int{1, 13, 11}}
	dev := &variant{tool: "tofu", version: []int{1, 14, 0}}
	terraform := &variant{tool: "terraform", version: []int{1, 17, 3}}

	tests := []struct {
		cond string
		v    *variant
		want bool
	}{
		{"tool", nil, false},
		{"tool", tofu, true},
		{"tool", terraform, true},
		{"tofu", nil, false},
		{"tofu", tofu, true},
		{"tofu", terraform, false},
		{"terraform", terraform, true},
		{"terraform", tofu, false},
		{"tofu:>=1.13", tofu, true},
		{"tofu:>=1.13.11", tofu, true},
		{"tofu:>=1.13.12", tofu, false},
		{"tofu:>=1.14", tofu, false},
		{"tofu:>=1.14", dev, true},
		{"tofu:<1.14", tofu, true},
		{"tofu:<1.13", tofu, false},
		{"tofu:>=1.0", terraform, false},
		{"tofu:<9", terraform, false},
		{"tofu:>=1.0", nil, false},
		{"terraform:>=1.17", terraform, true},
	}
	for _, tt := range tests {
		got, err := tt.v.condition(tt.cond)
		if err != nil {
			t.Errorf("condition(%q) failed: %v", tt.cond, err)
			continue
		}
		if got != tt.want {
			t.Errorf("condition(%q) with %+v = %v, want %v", tt.cond, tt.v, got, tt.want)
		}
	}

	// Mistakes fail even where the condition does not apply.
	for _, cond := range []string{"opentofu", "tool:>=1", "tofu:1.13", "tofu:=1.13", "tofu:>=", "tofu:>=1.x", "terraform:<=1.6"} {
		for _, v := range []*variant{nil, tofu, terraform} {
			if _, err := v.condition(cond); err == nil {
				t.Errorf("condition(%q) with %+v succeeded, want an error", cond, v)
			}
		}
	}
}

func TestParseVersion(t *testing.T) {
	tests := map[string][]int{
		"1.13.11":              {1, 13, 11},
		"v1.10":                {1, 10},
		"1.14.0-beta1":         {1, 14, 0},
		"1.18.0-alpha20261203": {1, 18, 0},
		"1.14.0-dev+abc":       {1, 14, 0},
	}
	for in, want := range tests {
		got, err := parseVersion(in)
		if err != nil {
			t.Errorf("parseVersion(%q) failed: %v", in, err)
			continue
		}
		if compareVersions(got, want) != 0 || len(got) != len(want) {
			t.Errorf("parseVersion(%q) = %v, want %v", in, got, want)
		}
	}
	for _, in := range []string{"", "main", "1..2", "1.x"} {
		if _, err := parseVersion(in); err == nil {
			t.Errorf("parseVersion(%q) succeeded, want an error", in)
		}
	}
}

func TestUsesTool(t *testing.T) {
	tests := map[string]bool{
		"curdle generate\n":                    false,
		"# Guard tool lines with [tofu].\n":    false,
		"[tool] curdle plan\n":                 true,
		"[!tofu] curdle generate\n":            true,
		"[terraform:>=1.6] curdle plan\n":      true,
		"tf version\n":                         true,
		"[tool] ! tf -chdir=x validate\n":      true,
		"curdle tf\n":                          false,
		"exec tfsec\n":                         false,
		"curdle list\n-- tf --\n[tool] tf x\n": false,
	}
	dir := t.TempDir()
	for script, want := range tests {
		file := filepath.Join(dir, "script.txtar")
		if err := os.WriteFile(file, []byte(script), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := usesTool(file)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("usesTool(%q) = %v, want %v", script, got, want)
		}
	}
}
