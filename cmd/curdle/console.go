package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/spf13/cobra"
	"github.com/zclconf/go-cty/cty"

	"github.com/xremming/opencurdle/internal/config"
)

// consoleArgs accepts an optional stack instance.
func consoleArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 1 {
		return fmt.Errorf("%s takes at most one stack instance, but got %q", cmd.Name(), args)
	}

	return nil
}

func console(opts *options) int {
	cfg, loader, _ := loadWithSource(opts)
	if cfg == nil {
		return 1
	}

	var id string
	if len(opts.filters) == 1 {
		id = opts.filters[0]
	}
	evaluator, ok := cfg.Console(id)
	if !ok {
		fmt.Fprintf(opts.stderr, "No stack instance %q exists. Run \"curdle list\" to see the stack instances.\n", id)
		return 1
	}

	// The source snippets of diagnostics come from the configuration's files
	// and from the line being evaluated.
	var input []byte
	writer := opts.diagnosticWriter(func() map[string]*hcl.File {
		files := maps.Clone(loader.Files())
		files[config.ConsoleFilename] = &hcl.File{Bytes: input}
		return files
	})

	interactive := isTerminal(opts.stdin)
	reader := bufio.NewReader(opts.stdin)
	failed := false
	for {
		// The prompt goes to standard error, so that standard output only
		// holds results.
		if interactive {
			fmt.Fprint(opts.stderr, "> ")
		}
		line, readErr := reader.ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			fmt.Fprintf(opts.stderr, "Failed to read the expressions: %s.\n", readErr)
			return 1
		}

		input = []byte(strings.TrimRight(line, "\r\n"))
		text := strings.TrimSpace(line)
		if text == "exit" {
			break
		}
		if text != "" {
			result, diags := evaluateLine(evaluator, input)
			if err := writer.write(diags); err != nil {
				fmt.Fprintf(opts.stderr, "Failed to write diagnostics: %s.\n", err)
			}
			if diags.HasErrors() {
				failed = true
			} else {
				fmt.Fprintln(opts.stdout, result)
			}
		}

		if errors.Is(readErr, io.EOF) {
			if interactive {
				fmt.Fprintln(opts.stderr)
			}
			break
		}
	}

	if failed {
		return 1
	}

	return 0
}

// evaluateLine parses and evaluates one expression and formats its value.
func evaluateLine(evaluator *config.Console, src []byte) (string, hcl.Diagnostics) {
	expr, diags := hclsyntax.ParseExpression(src, config.ConsoleFilename, hcl.InitialPos)
	if diags.HasErrors() {
		return "", diags
	}

	val, valDiags := evaluator.Eval(expr)
	diags = append(diags, valDiags...)
	if diags.HasErrors() {
		return "", diags
	}

	text, err := formatValue(val)
	if err != nil {
		return "", append(diags, &hcl.Diagnostic{
			Severity: hcl.DiagError,
			Summary:  "Invalid use of a secret or output",
			Detail:   capitalize(err.Error()) + ".",
			Subject:  expr.Range().Ptr(),
		})
	}

	return text, diags
}

// isTerminal reports whether r is a terminal, where the console shows a
// prompt.
func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()

	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// formatValue writes val as an HCL expression, the way "tofu console" shows
// values: lists, sets and maps are wrapped in tolist, toset and tomap, and
// strings with several lines become heredocs. Secrets and outputs of other
// stacks are shown as the references they stand for, such as
// "${secret.token}". An unknown value is shown as "(unknown)".
func formatValue(val cty.Value) (string, error) {
	val, _ = val.UnmarkDeep()

	var b strings.Builder
	if err := writeValue(&b, val, 0, true); err != nil {
		return "", err
	}

	return b.String(), nil
}

// writeValue writes val at the given indentation. Strings in lists are never
// heredocs, because the comma after an item cannot follow a heredoc's
// closing delimiter on its line.
func writeValue(b *strings.Builder, val cty.Value, indent int, heredoc bool) error {
	if !val.IsKnown() {
		b.WriteString("(unknown)")
		return nil
	}
	if val.IsNull() {
		b.WriteString("null")
		return nil
	}

	ty := val.Type()
	switch {
	case ty == cty.String:
		return writeString(b, val.AsString(), indent, heredoc)
	case ty == cty.Number:
		b.WriteString(val.AsBigFloat().Text('f', -1))
	case ty == cty.Bool:
		b.WriteString(strconv.FormatBool(val.True()))
	case ty.IsTupleType():
		return writeSequence(b, val, indent)
	case ty.IsListType():
		return writeWrapped(b, "tolist", val, indent, writeSequence)
	case ty.IsSetType():
		return writeWrapped(b, "toset", val, indent, writeSequence)
	case ty.IsObjectType():
		return writeMapping(b, val, indent)
	case ty.IsMapType():
		return writeWrapped(b, "tomap", val, indent, writeMapping)
	default:
		return fmt.Errorf("values of type %s cannot be shown", ty.FriendlyName())
	}

	return nil
}

func writeWrapped(b *strings.Builder, function string, val cty.Value, indent int, write func(*strings.Builder, cty.Value, int) error) error {
	b.WriteString(function + "(")
	if err := write(b, val, indent); err != nil {
		return err
	}
	b.WriteString(")")

	return nil
}

func writeSequence(b *strings.Builder, val cty.Value, indent int) error {
	b.WriteString("[")
	for it := val.ElementIterator(); it.Next(); {
		_, elem := it.Element()
		b.WriteString("\n" + strings.Repeat(" ", indent+2))
		if err := writeValue(b, elem, indent+2, false); err != nil {
			return err
		}
		b.WriteString(",")
	}
	if val.LengthInt() > 0 {
		b.WriteString("\n" + strings.Repeat(" ", indent))
	}
	b.WriteString("]")

	return nil
}

func writeMapping(b *strings.Builder, val cty.Value, indent int) error {
	b.WriteString("{")
	for it := val.ElementIterator(); it.Next(); {
		key, elem := it.Element()
		b.WriteString("\n" + strings.Repeat(" ", indent+2))
		b.WriteString(quotedString([]templateSegment{{text: key.AsString()}}))
		b.WriteString(" = ")
		if err := writeValue(b, elem, indent+2, true); err != nil {
			return err
		}
	}
	if val.LengthInt() > 0 {
		b.WriteString("\n" + strings.Repeat(" ", indent))
	}
	b.WriteString("}")

	return nil
}

// writeString writes s as a template, in which secrets and outputs of other
// stacks are interpolations of the references they stand for and literal
// text is escaped.
func writeString(b *strings.Builder, s string, indent int, heredoc bool) error {
	parts, malformed := config.SplitPlaceholders(s)
	if malformed {
		return errors.New("a function changed a secret or an output of another stack, which are only known when OpenTofu runs; they can only be used as they are or inserted into strings")
	}

	var segments []templateSegment
	for i, part := range parts {
		switch {
		case part.Secret != "":
			segments = append(segments, templateSegment{interpolation: "secret." + part.Secret})
		case part.Output != nil:
			segments = append(segments, templateSegment{interpolation: `needs["` + part.Output.Instance + `"]` + part.Output.Path})
		default:
			// Literal "$" signs right before an interpolation would escape
			// it, so they are interpolated themselves.
			text := strings.TrimRight(part.Text, "$")
			if signs := len(part.Text) - len(text); signs > 0 && i+1 < len(parts) && !parts[i+1].IsText() {
				segments = append(segments,
					templateSegment{text: text},
					templateSegment{interpolation: `"` + strings.Repeat("$", signs) + `"`})
				continue
			}
			segments = append(segments, templateSegment{text: part.Text})
		}
	}

	if text, ok := heredocString(segments, indent); heredoc && ok {
		b.WriteString(text)
	} else {
		b.WriteString(quotedString(segments))
	}

	return nil
}

// templateSegment is a piece of a string written as an HCL template: literal
// text or an interpolation.
type templateSegment struct {
	text string

	// interpolation is the expression of an interpolation, or empty for
	// literal text.
	interpolation string
}

// templateText escapes the sequences that start an interpolation or a
// directive in a template.
func templateText(s string) string {
	return strings.NewReplacer("${", "$${", "%{", "%%{").Replace(s)
}

// template joins segments into the source of a template, without quotes.
func template(segments []templateSegment, escape func(string) string) string {
	var b strings.Builder
	for _, segment := range segments {
		if segment.interpolation != "" {
			b.WriteString("${" + segment.interpolation + "}")
		} else {
			b.WriteString(escape(templateText(segment.text)))
		}
	}

	return b.String()
}

// quotedString writes a template as a quoted HCL string. Only literal text
// is escaped, because an interpolation holds an expression, whose own
// strings keep their quotes.
func quotedString(segments []templateSegment) string {
	return `"` + template(segments, quoteText) + `"`
}

// quoteText escapes text for a quoted HCL string. HCL has fewer escape
// sequences than Go, so strconv.Quote does not fit.
func quoteText(text string) string {
	var b strings.Builder
	for _, r := range text {
		switch {
		case r == '"' || r == '\\':
			b.WriteRune('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == utf8.RuneError || unicode.IsPrint(r) || r == ' ':
			b.WriteRune(r)
		case r > 0xFFFF:
			fmt.Fprintf(&b, `\U%08x`, r)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}

	return b.String()
}

// heredocString writes a template as a heredoc when it has several lines and
// a heredoc reads back as the same string: it must end with a newline and
// have no other control characters or line breaks than newlines, and no
// other whitespace than spaces and tabs.
//
// Nested heredocs are indented with <<-, which removes the common
// indentation of the lines that are not blank, so they also need a line that
// starts without whitespace. Blank lines are left as they are.
func heredocString(segments []templateSegment, indent int) (string, bool) {
	body, ok := strings.CutSuffix(template(segments, func(s string) string { return s }), "\n")
	if !ok || !strings.Contains(body, "\n") {
		return "", false
	}
	unusual := func(r rune) bool {
		return r != '\n' && r != '\t' && r != ' ' && (unicode.IsControl(r) || unicode.IsSpace(r))
	}
	if strings.ContainsFunc(body, unusual) {
		return "", false
	}

	lines := strings.Split(body, "\n")
	blank := func(line string) bool { return strings.Trim(line, " \t") == "" }
	operator := "<<"
	if indent > 0 {
		operator = "<<-"
		flush := slices.ContainsFunc(lines, func(line string) bool {
			return !blank(line) && line[0] != ' ' && line[0] != '\t'
		})
		if !flush {
			return "", false
		}
	}

	delimiter := "EOT"
	for i := 0; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == delimiter {
			delimiter += "_"
			i = -1
		}
	}

	prefix := strings.Repeat(" ", indent)
	var b strings.Builder
	b.WriteString(operator + delimiter + "\n")
	for _, line := range lines {
		if indent > 0 && !blank(line) {
			b.WriteString(prefix)
		}
		b.WriteString(line + "\n")
	}
	b.WriteString(prefix + delimiter)

	return b.String(), true
}
