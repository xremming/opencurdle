package main

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/xremming/opencurdle/internal/config"
	"github.com/xremming/opencurdle/internal/runner"
)

var docsDir = filepath.Join("..", "..", "docs", "src", "content", "docs")

// codeBlock is a fenced code block of a documentation page.
type codeBlock struct {
	// line is the line of the opening fence.
	line int

	// lang is the block's language, such as "hcl" or "console".
	lang string

	// title is the block's title attribute, the path of the file it shows.
	title string

	content string
}

var titleAttr = regexp.MustCompile(`\btitle="([^"]*)"`)

// codeBlocks returns the fenced code blocks of a Markdown page, without the
// indentation of the fence, such as that of a block in a list item.
func codeBlocks(page string) []codeBlock {
	var (
		blocks []codeBlock
		open   *codeBlock
		indent string
		lines  []string
	)
	for i, line := range strings.Split(page, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		if open == nil {
			info, ok := strings.CutPrefix(trimmed, "```")
			if !ok {
				continue
			}
			open = &codeBlock{line: i + 1}
			open.lang, _, _ = strings.Cut(info, " ")
			if m := titleAttr.FindStringSubmatch(info); m != nil {
				open.title = m[1]
			}
			indent = line[:len(line)-len(trimmed)]
			lines = nil
			continue
		}
		if trimmed == "```" {
			open.content = strings.Join(lines, "\n") + "\n"
			blocks = append(blocks, *open)
			open = nil
			continue
		}
		lines = append(lines, strings.TrimPrefix(line, indent))
	}

	return blocks
}

// docPages returns the documentation pages, by their path in the docs
// folder.
func docPages(t *testing.T) map[string]string {
	t.Helper()

	pages := map[string]string{}
	err := filepath.WalkDir(docsDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || (path.Ext(p) != ".md" && path.Ext(p) != ".mdx") {
			return err
		}
		content, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(docsDir, p)
		pages[filepath.ToSlash(rel)] = string(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) == 0 {
		t.Fatalf("no pages in %s", docsDir)
	}

	return pages
}

// TestDocsHCLParses checks that every HCL example in the documentation is
// valid HCL syntax, including those that show only part of a
// configuration.
func TestDocsHCLParses(t *testing.T) {
	for name, page := range docPages(t) {
		for _, block := range codeBlocks(page) {
			if block.lang != "hcl" {
				continue
			}
			_, diags := hclsyntax.ParseConfig([]byte(block.content), name, hcl.Pos{Line: block.line + 1, Column: 1})
			if diags.HasErrors() {
				t.Error(diags)
			}
		}
	}
}

// TestDocsExamples runs the examples in the documentation that show
// complete files, so that a page that walks through a configuration cannot
// drift from what OpenCurdle does with it. On a page, a code block with a
// title attribute is a file at that path, relative to a fresh folder that
// stands for the repository. In the order of the page:
//
//   - An HCL block, such as an OpenCurdle or OpenTofu file, is written.
//   - A console block runs its curdle commands in the folder of the last
//     curdle.hcl written, and its output must match.
//   - A block in any other language must equal the file, such as a file
//     that a command generated.
//
// At the end, the configuration must pass curdle validate. Pages without a
// titled block are skipped, as most examples show only part of a
// configuration.
func TestDocsExamples(t *testing.T) {
	pages := docPages(t)
	tested := 0
	for _, name := range slices.Sorted(maps.Keys(pages)) {
		blocks := codeBlocks(pages[name])
		if !slices.ContainsFunc(blocks, func(b codeBlock) bool { return b.title != "" }) {
			continue
		}
		tested++

		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			configDir := ""
			for _, block := range blocks {
				switch {
				case block.lang == "console":
					if configDir == "" {
						t.Fatalf("line %d: console block before any titled curdle.hcl", block.line)
					}
					runConsoleBlock(t, configDir, block)
				case block.title == "":
					// Only titled blocks are files.
				case block.lang == "hcl":
					file := filepath.Join(root, filepath.FromSlash(block.title))
					if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(file, []byte(block.content), 0o600); err != nil {
						t.Fatal(err)
					}
					if path.Base(block.title) == "curdle.hcl" {
						configDir = filepath.Dir(file)
					}
				default:
					got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(block.title)))
					if err != nil {
						t.Fatalf("line %d: %v", block.line, err)
					}
					if diff := cmp.Diff(block.content, string(got)); diff != "" {
						t.Errorf("line %d: %s (-documented +actual):\n%s", block.line, block.title, diff)
					}
				}
			}

			if configDir == "" {
				t.Fatal("no titled curdle.hcl")
			}
			if code, stdout, stderr := runCommand(t, "validate", "--dir", configDir); code != 0 {
				t.Errorf("curdle validate: code %d, stdout %q, stderr %q", code, stdout, stderr)
			}
		})
	}

	// Getting started has titled blocks, so none at all means that the
	// test no longer finds them.
	if tested == 0 {
		t.Error("no page has a titled code block")
	}
}

// runConsoleBlock runs the commands of a console block in dir, each on a
// line starting with "$ curdle", and checks that the lines that follow each
// are what it printed, to standard output and then to standard error.
func runConsoleBlock(t *testing.T, dir string, block codeBlock) {
	t.Helper()
	t.Chdir(dir)

	var commands, outputs []string
	for line := range strings.Lines(block.content) {
		if cmd, ok := strings.CutPrefix(line, "$ "); ok {
			commands = append(commands, strings.TrimSpace(cmd))
			outputs = append(outputs, "")
			continue
		}
		if len(commands) == 0 {
			t.Fatalf("line %d: console block does not start with a command", block.line)
		}
		outputs[len(outputs)-1] += line
	}

	for i, command := range commands {
		args := strings.Fields(command)
		if len(args) == 0 || args[0] != "curdle" {
			t.Fatalf("line %d: %q is not a curdle command", block.line, command)
		}
		code, stdout, stderr := runCommand(t, args[1:]...)
		if code != 0 {
			t.Errorf("line %d: %s: code %d, stderr %q", block.line, command, code, stderr)
		}
		if diff := cmp.Diff(outputs[i], stdout+stderr); diff != "" {
			t.Errorf("line %d: %s (-documented +actual):\n%s", block.line, command, diff)
		}
	}
}

// TestDocsPlanSummary checks the sample plan summary in the CLI reference,
// which needs a run that OpenTofu cannot make without real changes, against
// the summary of a made-up run with the same results.
func TestDocsPlanSummary(t *testing.T) {
	page := docPages(t)["reference/cli.md"]
	idx := slices.IndexFunc(codeBlocks(page), func(b codeBlock) bool {
		return strings.HasPrefix(b.content, "Plan summary for ")
	})
	if idx < 0 {
		t.Fatal("reference/cli.md has no sample plan summary")
	}
	documented := codeBlocks(page)[idx]

	result := func(id string, status runner.PlanStatus, c runner.PlanChanges) *runner.PlanResult {
		return &runner.PlanResult{Instance: &config.Instance{ID: id}, Status: status, Changes: c}
	}
	broken := result("dev/broken", runner.PlanFailed, runner.PlanChanges{})
	broken.Err = &runner.ToolError{Instance: "dev/broken", Command: "tofu plan", Err: errors.New("exit status 1")}
	database := result("dev/database", runner.Planned, runner.PlanChanges{Add: 1})
	database.WaitsFor = []string{"dev/network"}
	results := []*runner.PlanResult{
		broken,
		result("dev/legacy", runner.Planned, runner.PlanChanges{Destroy: 1, Destroyed: []string{"terraform_data.old"}}),
		result("dev/network", runner.Planned, runner.PlanChanges{Replace: 1, Replaced: []string{"terraform_data.network"}, Outputs: 1}),
		result("dev/quiet", runner.Planned, runner.PlanChanges{}),
		database,
	}

	var b strings.Builder
	writePlanText(&b, results, config.Tool{Name: config.ToolOpenTofu})
	// The blank line that sets the summary apart from OpenTofu's output is
	// not part of the sample.
	if diff := cmp.Diff(documented.content, strings.TrimPrefix(b.String(), "\n")); diff != "" {
		t.Errorf("reference/cli.md:%d: the sample plan summary (-documented +actual):\n%s", documented.line, diff)
	}
}
