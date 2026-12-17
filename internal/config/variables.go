package config

import (
	"fmt"

	"github.com/hashicorp/hcl/v2"
)

// expandVariables returns a layer body in which every attribute of a
// variables block appears as a variable block that sets only its value.
//
// The variables block is a shorthand for such variable blocks. Expanding it
// before the layers merge makes both forms one setting, so that a higher
// layer can override in one form a variable that a lower layer declares in
// the other, and the merge rules of variable blocks apply to both.
func expandVariables(body hcl.Body) hcl.Body {
	if body == nil {
		return nil
	}

	return &expandedLayer{Body: body}
}

// expandedLayer is a layer body whose variables blocks are expanded (see
// expandVariables).
type expandedLayer struct {
	hcl.Body
}

func (b *expandedLayer) Content(schema *hcl.BodySchema) (*hcl.BodyContent, hcl.Diagnostics) {
	content, diags := b.Body.Content(schema)
	return expandVariablesContent(content, diags)
}

func (b *expandedLayer) PartialContent(schema *hcl.BodySchema) (*hcl.BodyContent, hcl.Body, hcl.Diagnostics) {
	content, remain, diags := b.Body.PartialContent(schema)
	content, diags = expandVariablesContent(content, diags)
	return content, remain, diags
}

func expandVariablesContent(content *hcl.BodyContent, diags hcl.Diagnostics) (*hcl.BodyContent, hcl.Diagnostics) {
	if content == nil {
		return content, diags
	}

	declared := map[string]*hcl.Block{}
	for _, block := range content.Blocks {
		if block.Type == "variable" {
			declared[block.Labels[0]] = block
		}
	}

	expanded := *content
	expanded.Blocks = make([]*hcl.Block, 0, len(content.Blocks))
	var previous *hcl.Block
	for _, block := range content.Blocks {
		if block.Type != "variables" {
			expanded.Blocks = append(expanded.Blocks, block)
			continue
		}
		// Once expanded, the attributes of a second variables block would
		// silently join the first one's, so it is reported here, where the
		// block still exists.
		if previous != nil {
			diags = append(diags, duplicateBlockDiag(block, previous))
			continue
		}
		previous = block

		attrs, attrDiags := block.Body.JustAttributes()
		diags = append(diags, attrDiags...)
		for _, attr := range sortedAttributes(attrs) {
			// Within one layer, the two forms cannot be ordered, so neither
			// can override the other.
			if other := declared[attr.Name]; other != nil {
				diags = append(diags, &hcl.Diagnostic{
					Severity: hcl.DiagError,
					Summary:  "Duplicate variable",
					Detail: fmt.Sprintf(
						"The variable %q is also declared in a variable block at %s, in the same layer. Set it in one place only; a higher layer can override it in either form.",
						attr.Name, other.DefRange,
					),
					Subject: attr.NameRange.Ptr(),
				})
				continue
			}
			expanded.Blocks = append(expanded.Blocks, &hcl.Block{
				Type:        "variable",
				Labels:      []string{attr.Name},
				Body:        &valueBody{attr: attr},
				DefRange:    attr.NameRange,
				TypeRange:   attr.NameRange,
				LabelRanges: []hcl.Range{attr.NameRange},
			})
		}
	}

	return &expanded, diags
}

// valueBody is the body of a variable block that a variables block
// attribute stands for: it sets only the value, with the attribute's
// expression and ranges, so that diagnostics and explain point at the
// attribute as written.
type valueBody struct {
	attr *hcl.Attribute
}

var _ hcl.Body = (*valueBody)(nil)

func (b *valueBody) Content(schema *hcl.BodySchema) (*hcl.BodyContent, hcl.Diagnostics) {
	content, _, diags := b.PartialContent(schema)
	for _, attr := range schema.Attributes {
		if attr.Name == "value" {
			return content, diags
		}
	}

	return content, append(diags, &hcl.Diagnostic{
		Severity: hcl.DiagError,
		Summary:  "Unsupported argument",
		Detail:   `An argument named "value" is not expected here.`,
		Subject:  b.attr.NameRange.Ptr(),
	})
}

func (b *valueBody) PartialContent(schema *hcl.BodySchema) (*hcl.BodyContent, hcl.Body, hcl.Diagnostics) {
	var diags hcl.Diagnostics
	content := &hcl.BodyContent{Attributes: hcl.Attributes{}, MissingItemRange: b.MissingItemRange()}
	for _, attr := range schema.Attributes {
		switch {
		case attr.Name == "value":
			content.Attributes["value"] = b.value()
		case attr.Required:
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "Missing required argument",
				Detail:   fmt.Sprintf("The argument %q is required, but no definition was found.", attr.Name),
				Subject:  b.MissingItemRange().Ptr(),
			})
		}
	}

	return content, hcl.EmptyBody(), diags
}

func (b *valueBody) JustAttributes() (hcl.Attributes, hcl.Diagnostics) {
	return hcl.Attributes{"value": b.value()}, nil
}

func (b *valueBody) MissingItemRange() hcl.Range {
	return hcl.Range{Filename: b.attr.Range.Filename, Start: b.attr.Range.End, End: b.attr.Range.End}
}

func (b *valueBody) value() *hcl.Attribute {
	value := *b.attr
	value.Name = "value"
	return &value
}
