package config

import (
	"errors"
	"strings"

	"github.com/zclconf/go-cty/cty"
)

// Placeholders are delimited by NUL bytes, which have no use in
// configuration values, so a placeholder is not confused with text a user
// wrote.
const (
	placeholderPrefix = "\x00curdle-"
	placeholderSuffix = "\x00"
	secretKind        = "secret:"
	outputKind        = "output:"

	// outputSeparator separates an output placeholder's instance from its
	// path.
	outputSeparator = "\x01"
)

// SecretPlaceholder returns the string that stands in for the value of the
// named secret during evaluation. Placeholders survive string interpolation,
// so "Bearer ${secret.token}" keeps its structure and the renderer can turn it
// into a reference that OpenTofu resolves when it runs.
func SecretPlaceholder(name string) string {
	return placeholderPrefix + secretKind + name + placeholderSuffix
}

// OutputPlaceholder returns the string that stands in for an output of
// another stack instance during evaluation, like SecretPlaceholder does for
// secrets.
func OutputPlaceholder(ref OutputRef) string {
	return placeholderPrefix + outputKind + ref.Instance + outputSeparator + ref.Path + placeholderSuffix
}

// StringPart is a piece of a string that may contain placeholders: literal
// text, a reference to a secret, or a reference to an output of another stack
// instance.
type StringPart struct {
	Text string

	// Secret is the name of the referenced secret, or empty.
	Secret string

	// Output is the referenced output, or nil.
	Output *OutputRef
}

func (p StringPart) isRef() bool {
	return p.Secret != "" || p.Output != nil
}

// Expr returns the expression a reference part stands for, as it is written
// in the configuration, such as secret.token or
// needs["global/dns"].zones["a"]. It returns "" for literal text.
func (p StringPart) Expr() string {
	switch {
	case p.Secret != "":
		return "secret." + p.Secret
	case p.Output != nil:
		return "needs[" + quoteHCL(p.Output.Instance) + "]" + p.Output.Path
	default:
		return ""
	}
}

// Template is a string value split into literal text and the references its
// placeholders stand for. Every consumer of evaluated strings reads them
// through a Template, so that placeholders are interpreted by one set of
// rules.
type Template []StringPart

// ParseTemplate splits s into literal text and the references its
// placeholders stand for. It fails when a placeholder is truncated or
// malformed, or when the text holds a NUL byte outside a placeholder, which
// happens when a function changed a placeholder's text.
func ParseTemplate(s string) (Template, error) {
	var t Template
	text := func(s string) error {
		if s == "" {
			return nil
		}
		if strings.Contains(s, "\x00") {
			return errors.New("the text contains a NUL character")
		}
		t = append(t, StringPart{Text: s})
		return nil
	}

	for {
		start := strings.Index(s, placeholderPrefix)
		if start < 0 {
			break
		}
		if err := text(s[:start]); err != nil {
			return nil, err
		}

		content, after, ok := strings.Cut(s[start+len(placeholderPrefix):], placeholderSuffix)
		if !ok {
			return nil, errors.New("a placeholder is truncated")
		}
		part, err := parsePlaceholder(content)
		if err != nil {
			return nil, err
		}
		t = append(t, part)
		s = after
	}
	if err := text(s); err != nil {
		return nil, err
	}

	return t, nil
}

func parsePlaceholder(content string) (StringPart, error) {
	if name, ok := strings.CutPrefix(content, secretKind); ok {
		if name == "" {
			return StringPart{}, errors.New("a secret placeholder has no name")
		}
		return StringPart{Secret: name}, nil
	}

	if ref, ok := strings.CutPrefix(content, outputKind); ok {
		instance, path, ok := strings.Cut(ref, outputSeparator)
		if !ok || instance == "" || path == "" {
			return StringPart{}, errors.New("an output placeholder has no instance or no path")
		}
		return StringPart{Output: &OutputRef{Instance: instance, Path: path}}, nil
	}

	return StringPart{}, errors.New("a placeholder has an unknown kind")
}

// TemplateOf parses the string value v, ignoring its marks.
func TemplateOf(v cty.Value) (Template, error) {
	v, _ = v.UnmarkDeep()
	if !v.IsKnown() || v.IsNull() || v.Type() != cty.String {
		return nil, errors.New("the value is not a known string")
	}

	return ParseTemplate(v.AsString())
}

// HasRefs reports whether the template references a secret or an output.
func (t Template) HasRefs() bool {
	for _, p := range t {
		if p.isRef() {
			return true
		}
	}

	return false
}

// Format writes the template as the source of an HCL template, without
// quotes. Each reference becomes an interpolation of what ref returns for
// it, and literal text is escaped with EscapeTemplate and then passed to text,
// which may be nil.
//
// Literal "$" signs right before an interpolation would turn it into the
// escape sequence "$${", so they are written as an interpolation of their
// own: "a$" before secret.x becomes a${"$"}${secret.x}. Inside it, "$$" before
// the closing quote is literal text, so any number of signs works. That
// interpolation is HCL source, not text, so text never sees it.
func (t Template) Format(ref func(StringPart) string, text func(string) string) string {
	if text == nil {
		text = func(s string) string { return s }
	}

	var b strings.Builder
	for i, p := range t {
		if p.isRef() {
			b.WriteString("${" + ref(p) + "}")
			continue
		}

		literal := strings.TrimRight(p.Text, "$")
		signs := len(p.Text) - len(literal)
		if signs == 0 || i+1 == len(t) || !t[i+1].isRef() {
			b.WriteString(text(EscapeTemplate(p.Text)))
			continue
		}
		// EscapeTemplate never changes trailing "$" signs, so trimming them
		// first leaves the rest escaped as before.
		b.WriteString(text(EscapeTemplate(literal)))
		b.WriteString(`${"` + strings.Repeat("$", signs) + `"}`)
	}

	return b.String()
}

// Resolve returns the template's string with each reference replaced by the
// value that value returns for it.
func (t Template) Resolve(value func(StringPart) (string, error)) (string, error) {
	var b strings.Builder
	for _, p := range t {
		if !p.isRef() {
			b.WriteString(p.Text)
			continue
		}
		v, err := value(p)
		if err != nil {
			return "", err
		}
		b.WriteString(v)
	}

	return b.String(), nil
}

// EscapeTemplate escapes the sequences that OpenTofu and HCL read as the
// start of an interpolation or a directive in a template.
func EscapeTemplate(s string) string {
	s = strings.ReplaceAll(s, "${", "$${")
	return strings.ReplaceAll(s, "%{", "%%{")
}

// RemoteStateName names the terraform_remote_state data source that reads
// the state of an instance, such as "global_dns" for global/dns.
func RemoteStateName(instanceID string) string {
	return strings.ReplaceAll(instanceID, "/", "_")
}

// IsText reports whether the part is literal text.
func (p StringPart) IsText() bool {
	return !p.isRef()
}

// SplitPlaceholders splits s like ParseTemplate, and reports whether s
// contained a malformed placeholder instead of an error.
func SplitPlaceholders(s string) ([]StringPart, bool) {
	t, err := ParseTemplate(s)
	if err != nil {
		return nil, true
	}

	return t, false
}
