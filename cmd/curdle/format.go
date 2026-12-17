package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf8"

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
	// Failures are diagnostics too, so that tools that read --diagnostics
	// see every one of them in the format they read.
	failed := false
	report := func(diags hcl.Diagnostics) {
		if err := diagWriter.write(diags); err != nil {
			fmt.Fprintf(c.stderr, "Failed to write diagnostics: %s.\n", err)
		}
		failed = failed || diags.HasErrors()
	}

	dir, diags := configDir(loader, c.dir)
	report(diags)
	if diags.HasErrors() {
		return 1
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		report(fileError("read", "configuration directory", dir, err))
		return 1
	}

	var unformatted []string
	for _, entry := range entries {
		// Only the files the loader reads are formatted, so other tools'
		// files, such as .tflint.hcl, are left alone.
		if entry.IsDir() || !config.IsConfigFile(entry.Name()) {
			continue
		}
		name := filepath.Join(dir, entry.Name())
		src, err := os.ReadFile(name)
		if err != nil {
			report(fileError("read", "configuration file", name, err))
			continue
		}

		// A file with syntax errors is left alone: formatting it could
		// make the mistake harder to find.
		file, diags := hclsyntax.ParseConfig(src, name, hcl.Pos{Line: 1, Column: 1})
		files[name] = file
		if diags.HasErrors() {
			report(diags)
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
			report(fileError("read", "configuration file", name, err))
			continue
		}
		if err := os.WriteFile(name, formatted, info.Mode().Perm()); err != nil {
			report(fileError("write", "configuration file", name, err))
			continue
		}
		fmt.Fprintf(c.stdout, "Formatted %s.\n", name)
	}

	if checkOnly && len(unformatted) > 0 {
		// Tools get a diagnostic for each file, which GitHub shows on its
		// first unformatted line, while people get the summary.
		if c.diagnostics != "text" {
			for _, name := range unformatted {
				report(hcl.Diagnostics{{
					Severity: hcl.DiagError,
					Summary:  "File is not formatted",
					Detail:   `Run "curdle fmt" to format it.`,
					Subject:  firstChange(name, files[name].Bytes, hclwrite.Format(files[name].Bytes)).Ptr(),
				}})
			}
			return 1
		}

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

// fileError returns the diagnostic for a file or folder that could not be
// read or written, worded as the loader words its own: action is "read" or
// "write", and what is "configuration file" or "configuration directory".
func fileError(action, what, name string, err error) hcl.Diagnostics {
	return hcl.Diagnostics{{
		Severity: hcl.DiagError,
		Summary:  fmt.Sprintf("Failed to %s %s", action, what),
		Detail:   fmt.Sprintf("Could not %s %s: %s.", action, name, err),
	}}
}

// firstChange returns the range of the first line of src that formatting
// changes.
func firstChange(name string, src, formatted []byte) hcl.Range {
	pos := hcl.Pos{Line: 1, Column: 1}
	for i := 0; i < len(src) && i < len(formatted) && src[i] == formatted[i]; i++ {
		if src[i] == '\n' {
			pos = hcl.Pos{Line: pos.Line + 1, Column: 1, Byte: i + 1}
		}
	}
	line, _, _ := bytes.Cut(src[pos.Byte:], []byte("\n"))
	end := hcl.Pos{Line: pos.Line, Column: 1 + utf8.RuneCount(line), Byte: pos.Byte + len(line)}

	return hcl.Range{Filename: name, Start: pos, End: end}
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
