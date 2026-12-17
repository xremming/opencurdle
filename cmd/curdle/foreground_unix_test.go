//go:build unix

package main

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

// TestInForegroundWithoutTerminal runs the test binary in a new session,
// which has no controlling terminal, as under a CI runner or a supervisor.
func TestInForegroundWithoutTerminal(t *testing.T) {
	if os.Getenv("CURDLE_TEST_FOREGROUND") == "1" {
		if inForeground() {
			os.Stdout.WriteString("foreground")
		} else {
			os.Stdout.WriteString("not in the foreground")
		}
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestInForegroundWithoutTerminal$")
	cmd.Env = append(os.Environ(), "CURDLE_TEST_FOREGROUND=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// Standard input is /dev/null, which a check of standard input would
	// take for a terminal.
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out), "not in the foreground") {
		t.Errorf("output %q, want not in the foreground", out)
	}
}
