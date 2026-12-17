package e2e

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWrapper(t *testing.T) {
	dir := t.TempDir()
	tool := filepath.Join(dir, "real-tofu")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\necho \"ran $*\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(dir, "tofu")
	if err := writeWrapper(wrapper, "tofu", tool); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		args []string
		ran  bool
	}{
		{[]string{"init", "-input=false"}, true},
		{[]string{"-chdir=stacks/dev_app", "plan", "-input=false"}, true},
		{[]string{"-chdir=stacks/dev_app", "providers", "lock", "-platform=linux_amd64"}, true},
		{[]string{"-version"}, true},
		{[]string{}, true},
		{[]string{"apply", "-auto-approve"}, false},
		{[]string{"-chdir=stacks/dev_app", "destroy"}, false},
		{[]string{"refresh"}, false},
		{[]string{"test"}, false},
		{[]string{"-chdir=stacks/dev_app", "workspace", "new", "staging"}, true},
		{[]string{"state", "rm", "terraform_data.app"}, false},
		{[]string{"force-unlock", "-force", "id"}, false},
		{[]string{"login"}, false},
		// Only the command counts, not a later argument that looks like one.
		{[]string{"apply", "plan"}, false},
	}
	for _, tt := range tests {
		out, err := exec.Command(wrapper, tt.args...).CombinedOutput()
		var exitErr *exec.ExitError
		switch {
		case tt.ran && (err != nil || string(out) != "ran "+strings.Join(tt.args, " ")+"\n"):
			t.Errorf("%q: err %v, output %q, want the tool to run", tt.args, err, out)
		case !tt.ran && (!errors.As(err, &exitErr) || exitErr.ExitCode() != 99 || !strings.Contains(string(out), "The end-to-end tests do not run")):
			t.Errorf("%q: err %v, output %q, want it refused", tt.args, err, out)
		}
	}
}
