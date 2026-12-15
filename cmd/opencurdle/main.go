// Command opencurdle generates and runs OpenTofu stacks from an HCL
// configuration.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/hashicorp/hcl/v2"
	"github.com/xremming/opencurdle/internal/config"
)

const usage = `Usage: opencurdle <command> [arguments]

Commands:
  inspect [dir]  Load the configuration in dir (default ".") and print the
                 evaluated stack instances as JSON.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}

	switch args[0] {
	case "inspect":
		if len(args) > 2 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		dir := "."
		if len(args) == 2 {
			dir = args[1]
		}
		return inspect(dir, stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "Unknown command %q.\n\n%s", args[0], usage)
		return 2
	}
}

func inspect(dir string, stdout, stderr io.Writer) int {
	loader := config.NewLoader()
	cfg, diags := loader.LoadDir(dir)
	if len(diags) > 0 {
		writer := hcl.NewDiagnosticTextWriter(stderr, loader.Files(), 100, false)
		if err := writer.WriteDiagnostics(diags); err != nil {
			fmt.Fprintf(stderr, "Failed to write diagnostics: %s.\n", err)
		}
	}
	if diags.HasErrors() {
		return 1
	}

	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(inspectConfig(cfg)); err != nil {
		fmt.Fprintf(stderr, "Failed to write the configuration: %s.\n", err)
		return 1
	}

	return 0
}
