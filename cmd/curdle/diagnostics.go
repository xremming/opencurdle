package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/hashicorp/hcl/v2"
)

// diagnosticFormats lists the values of the --diagnostics flag. Everything
// but text is meant for tools: editors, linters and CI annotations.
var diagnosticFormats = []string{"text", "compact", "json", "github"}

// diagnosticWriter prints diagnostics in the format chosen with
// --diagnostics.
type diagnosticWriter struct {
	format string

	// stdout receives GitHub workflow commands, which the runner only reads
	// from standard output; stderr receives every other format.
	stdout, stderr io.Writer

	// files returns the parsed files, for the source snippets of the text
	// format.
	files func() map[string]*hcl.File
}

func (w *diagnosticWriter) write(diags hcl.Diagnostics) error {
	if len(diags) == 0 {
		return nil
	}

	switch w.format {
	case "compact":
		for _, diag := range diags {
			if _, err := fmt.Fprintln(w.stderr, compactDiagnostic(diag)); err != nil {
				return err
			}
		}
	case "json":
		encoder := json.NewEncoder(w.stderr)
		encoder.SetEscapeHTML(false)
		for _, diag := range diags {
			if err := encoder.Encode(jsonDiagnostic(diag)); err != nil {
				return err
			}
		}
	case "github":
		for _, diag := range diags {
			if _, err := fmt.Fprintln(w.stdout, githubDiagnostic(diag)); err != nil {
				return err
			}
		}
	default:
		var files map[string]*hcl.File
		if w.files != nil {
			files = w.files()
		}
		return hcl.NewDiagnosticTextWriter(w.stderr, files, 100, false).WriteDiagnostics(diags)
	}

	return nil
}

func severity(diag *hcl.Diagnostic) string {
	if diag.Severity == hcl.DiagWarning {
		return "warning"
	}

	return "error"
}

// oneLine joins the lines of s, because the compact format has one line per
// diagnostic.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// compactDiagnostic formats diag as "file:line:column: severity: summary:
// detail", the format that compilers use and that editors, linters and
// problem matchers parse.
func compactDiagnostic(diag *hcl.Diagnostic) string {
	var b strings.Builder
	if diag.Subject != nil {
		fmt.Fprintf(&b, "%s:%d:%d: ", diag.Subject.Filename, diag.Subject.Start.Line, diag.Subject.Start.Column)
	}
	b.WriteString(severity(diag) + ": " + oneLine(diag.Summary))
	if diag.Detail != "" {
		b.WriteString(": " + oneLine(diag.Detail))
	}

	return b.String()
}

type jsonPos struct {
	Line   int `json:"line"`
	Column int `json:"column"`
	Byte   int `json:"byte"`
}

type jsonRange struct {
	Filename string  `json:"filename"`
	Start    jsonPos `json:"start"`
	End      jsonPos `json:"end"`
}

// jsonDiag has the shape of a diagnostic in the JSON output of "tofu
// validate", so that tools written for one can read the other.
type jsonDiag struct {
	Severity string     `json:"severity"`
	Summary  string     `json:"summary"`
	Detail   string     `json:"detail,omitempty"`
	Range    *jsonRange `json:"range,omitempty"`
}

func jsonDiagnostic(diag *hcl.Diagnostic) jsonDiag {
	out := jsonDiag{Severity: severity(diag), Summary: diag.Summary, Detail: diag.Detail}
	if rng := diag.Subject; rng != nil {
		out.Range = &jsonRange{
			Filename: rng.Filename,
			Start:    jsonPos{Line: rng.Start.Line, Column: rng.Start.Column, Byte: rng.Start.Byte},
			End:      jsonPos{Line: rng.End.Line, Column: rng.End.Column, Byte: rng.End.Byte},
		}
	}

	return out
}

// githubDiagnostic formats diag as a GitHub Actions workflow command, which
// shows it as an annotation on the file and line it refers to.
func githubDiagnostic(diag *hcl.Diagnostic) string {
	var props []string
	if rng := diag.Subject; rng != nil {
		props = append(props,
			"file="+githubProperty(githubPath(rng.Filename)),
			fmt.Sprintf("line=%d", rng.Start.Line),
			fmt.Sprintf("col=%d", rng.Start.Column),
			fmt.Sprintf("endLine=%d", rng.End.Line),
			fmt.Sprintf("endColumn=%d", rng.End.Column),
		)
	}
	props = append(props, "title="+githubProperty(diag.Summary))

	message := diag.Detail
	if message == "" {
		message = diag.Summary
	}

	return "::" + severity(diag) + " " + strings.Join(props, ",") + "::" + githubData(message)
}

// githubPath returns filename relative to the root of its repository, which
// is what GitHub resolves the file of an annotation against. File names are
// relative to the working directory, or absolute, so a job that runs in a
// subfolder would otherwise annotate files that do not exist. Without a
// repository, as in a checkout without .git, the root is GITHUB_WORKSPACE.
// Other files keep their name.
func githubPath(filename string) string {
	abs, err := filepath.Abs(filename)
	if err != nil {
		return filename
	}
	root := repositoryRoot(filepath.Dir(abs))
	if root == "" {
		root = os.Getenv("GITHUB_WORKSPACE")
	}
	if root == "" {
		return filename
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || isOutside(rel) {
		return filename
	}

	return filepath.ToSlash(rel)
}

// githubData escapes the message of a workflow command.
func githubData(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(s)
}

// githubProperty escapes a property value of a workflow command, which also
// cannot contain the separators of the property list.
func githubProperty(s string) string {
	return strings.NewReplacer(":", "%3A", ",", "%2C").Replace(githubData(s))
}
