// Command opencurdle generates and runs OpenTofu stacks from an HCL
// configuration.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/hashicorp/hcl/v2"
	"github.com/xremming/opencurdle/internal/config"
	"github.com/xremming/opencurdle/internal/render"
)

const usage = `Usage: opencurdle <command> [arguments]

Commands:
  generate [dir]  Load the configuration in dir (default ".") and write the
                  OpenTofu files of every stack instance into the stacks folder.
  inspect [dir]   Load the configuration in dir (default ".") and print the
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

	commands := map[string]func(dir string, stdout, stderr io.Writer) int{
		"generate": generate,
		"inspect":  inspect,
	}

	if command, ok := commands[args[0]]; ok {
		if len(args) > 2 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		dir := "."
		if len(args) == 2 {
			dir = args[1]
		}
		return command(dir, stdout, stderr)
	}

	switch args[0] {
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "Unknown command %q.\n\n%s", args[0], usage)
		return 2
	}
}

// load loads the configuration in dir and prints its diagnostics. It returns
// nil when the configuration has errors.
func load(dir string, stderr io.Writer) *config.Config {
	loader := config.NewLoader()
	cfg, diags := loader.LoadDir(dir)
	if len(diags) > 0 {
		writer := hcl.NewDiagnosticTextWriter(stderr, loader.Files(), 100, false)
		if err := writer.WriteDiagnostics(diags); err != nil {
			fmt.Fprintf(stderr, "Failed to write diagnostics: %s.\n", err)
		}
	}
	if diags.HasErrors() {
		return nil
	}

	return cfg
}

func generate(dir string, stdout, stderr io.Writer) int {
	cfg := load(dir, stderr)
	if cfg == nil {
		return 1
	}

	files, err := render.Render(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "Failed to generate the stacks:\n%s\n", err)
		return 1
	}

	changed, err := render.Write(cfg.StacksDir, files)
	for _, path := range changed {
		fmt.Fprintf(stdout, "Wrote %s.\n", filepath.Join(cfg.StacksDir, filepath.FromSlash(path)))
	}
	if err != nil {
		fmt.Fprintf(stderr, "Failed to write the stacks: %s.\n", err)
		return 1
	}

	instances := "stack instances"
	if len(cfg.Instances) == 1 {
		instances = "stack instance"
	}
	fmt.Fprintf(stdout, "Generated %d %s into %s; %d of %d files changed.\n",
		len(cfg.Instances), instances, cfg.StacksDir, len(changed), len(files))

	return 0
}

func inspect(dir string, stdout, stderr io.Writer) int {
	cfg := load(dir, stderr)
	if cfg == nil {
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
