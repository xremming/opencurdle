package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"

	"github.com/xremming/opencurdle/internal/config"
	"github.com/xremming/opencurdle/internal/textdiff"
)

// formatCommand rewrites the configuration files in the canonical HCL style,
// the same style "tofu fmt" uses for .tf files. With --check it only reports
// the files that are not formatted.
func formatCommand(c *cli, checkOnly bool) int {
	loader := config.NewLoader()
	files := map[string]*hcl.File{}
	diagWriter := c.diagnosticWriter(func() map[string]*hcl.File { return files })

	dir, diags := configDir(loader, c.dir)
	if diags.HasErrors() {
		_ = diagWriter.write(diags)
		return 1
	}
	_ = diagWriter.write(diags)

	entries, err := os.ReadDir(dir)
	if err != nil {
		fmt.Fprintf(c.stderr, "Failed to read %s: %s.\n", dir, err)
		return 1
	}

	var unformatted []string
	failed := false
	for _, entry := range entries {
		// Only the files the loader reads are formatted, so other tools'
		// files, such as .tflint.hcl, are left alone.
		if entry.IsDir() || !config.IsConfigFile(entry.Name()) {
			continue
		}
		name := filepath.Join(dir, entry.Name())
		src, err := os.ReadFile(name)
		if err != nil {
			fmt.Fprintf(c.stderr, "Failed to read %s: %s.\n", name, err)
			failed = true
			continue
		}

		// A file with syntax errors is left alone: formatting it could
		// make the mistake harder to find.
		file, diags := hclsyntax.ParseConfig(src, name, hcl.Pos{Line: 1, Column: 1})
		files[name] = file
		if diags.HasErrors() {
			_ = diagWriter.write(diags)
			failed = true
			continue
		}

		formatted := hclwrite.Format(src)
		if bytes.Equal(formatted, src) {
			continue
		}
		unformatted = append(unformatted, name)

		if checkOnly {
			fmt.Fprintf(c.stdout, "%s is not formatted.\n", name)
			fmt.Fprint(c.stdout, textdiff.Unified(name, name+" (formatted)", string(src), string(formatted)))
			fmt.Fprintln(c.stdout)
			continue
		}
		info, err := entry.Info()
		if err != nil {
			fmt.Fprintf(c.stderr, "Failed to read %s: %s.\n", name, err)
			failed = true
			continue
		}
		if err := os.WriteFile(name, formatted, info.Mode().Perm()); err != nil {
			fmt.Fprintf(c.stderr, "Failed to write %s: %s.\n", name, err)
			failed = true
			continue
		}
		fmt.Fprintf(c.stdout, "Formatted %s.\n", name)
	}

	if checkOnly && len(unformatted) > 0 {
		verb, pronoun := "are", "them"
		if len(unformatted) == 1 {
			verb, pronoun = "is", "it"
		}
		fmt.Fprintf(c.stderr, "Found %s that %s not formatted. Run \"curdle fmt\" to format %s.\n",
			plural(len(unformatted), "configuration file"), verb, pronoun)
		return 1
	}
	if failed {
		return 1
	}

	return 0
}

// validate loads the configuration, builds the dependency graph and renders
// every stack instance without writing anything, so that editors and hooks
// can report every problem the other commands would find.
func validate(c *cli) int {
	cfg, g, _ := loadGraph(c, &selection{})
	if g == nil {
		return 1
	}
	if _, ok := renderFiles(c, cfg); !ok {
		return 1
	}

	fmt.Fprintf(c.stdout, "The configuration is valid: %s.\n", plural(len(cfg.Instances), "stack instance"))

	return 0
}
