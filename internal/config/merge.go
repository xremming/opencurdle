package config

import (
	"fmt"
	"maps"
	"strings"

	"github.com/hashicorp/hcl/v2"
)

// singletonBlocks lists the labeled block types of which a layer holds at most
// one. A higher layer's block of such a type replaces a lower layer's block
// when their labels differ, because merging a "gcs" backend into a "local" one
// would produce a configuration that neither layer asked for.
var singletonBlocks = map[string]bool{
	"backend": true,
}

// mergedBody presents several bodies as one, applying OpenCurdle's layering
// rules: attributes from higher layers replace those from lower layers
// entirely, and blocks with the same type and labels merge recursively.
//
// Merging happens at the hcl.Body level, before any evaluation, so that
// expressions keep their own source ranges and are evaluated lazily in the
// context of the stack instance that uses them.
type mergedBody struct {
	// layers is ordered from the lowest to the highest precedence.
	layers []hcl.Body
}

var _ hcl.Body = (*mergedBody)(nil)

// mergeBodies returns a body that merges the given layers, ordered from the
// lowest to the highest precedence. Nil layers are skipped.
func mergeBodies(layers ...hcl.Body) hcl.Body {
	present := make([]hcl.Body, 0, len(layers))
	for _, layer := range layers {
		if layer != nil {
			present = append(present, layer)
		}
	}

	switch len(present) {
	case 0:
		return hcl.EmptyBody()
	case 1:
		return present[0]
	default:
		return &mergedBody{layers: present}
	}
}

// layerBodies returns the layers of a body that mergeBodies returned, from
// the lowest to the highest precedence, or the body itself when it is not
// merged.
func layerBodies(body hcl.Body) []hcl.Body {
	merged, ok := body.(*mergedBody)
	if !ok {
		return []hcl.Body{body}
	}

	var out []hcl.Body
	for _, layer := range merged.layers {
		out = append(out, layerBodies(layer)...)
	}

	return out
}

func (b *mergedBody) Content(schema *hcl.BodySchema) (*hcl.BodyContent, hcl.Diagnostics) {
	content, _, diags := b.content(schema, false)
	return content, diags
}

func (b *mergedBody) PartialContent(schema *hcl.BodySchema) (*hcl.BodyContent, hcl.Body, hcl.Diagnostics) {
	return b.content(schema, true)
}

func (b *mergedBody) content(schema *hcl.BodySchema, partial bool) (*hcl.BodyContent, hcl.Body, hcl.Diagnostics) {
	var diags hcl.Diagnostics

	// A required attribute may come from any layer, so requirements are only
	// checked once all layers have been combined.
	relaxed := relaxSchema(schema)

	result := &hcl.BodyContent{
		Attributes:       hcl.Attributes{},
		MissingItemRange: b.MissingItemRange(),
	}

	var remains []hcl.Body
	var layerBlocks [][]*hcl.Block
	for _, layer := range b.layers {
		var content *hcl.BodyContent
		var layerDiags hcl.Diagnostics
		if partial {
			var remain hcl.Body
			content, remain, layerDiags = layer.PartialContent(relaxed)
			remains = append(remains, remain)
		} else {
			content, layerDiags = layer.Content(relaxed)
		}
		diags = append(diags, layerDiags...)
		if content == nil {
			continue
		}

		maps.Copy(result.Attributes, content.Attributes)
		layerBlocks = append(layerBlocks, content.Blocks)
	}

	for _, attrSchema := range schema.Attributes {
		if attrSchema.Required && result.Attributes[attrSchema.Name] == nil {
			missing := result.MissingItemRange
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "Missing required argument",
				Detail:   fmt.Sprintf("The argument %q is required, but no definition was found.", attrSchema.Name),
				Subject:  &missing,
			})
		}
	}

	blocks, blockDiags := mergeBlocks(layerBlocks)
	diags = append(diags, blockDiags...)
	result.Blocks = blocks

	var remain hcl.Body
	if partial {
		remain = mergeBodies(remains...)
	}

	return result, remain, diags
}

func (b *mergedBody) JustAttributes() (hcl.Attributes, hcl.Diagnostics) {
	var diags hcl.Diagnostics
	attrs := hcl.Attributes{}
	for _, layer := range b.layers {
		layerAttrs, layerDiags := layer.JustAttributes()
		diags = append(diags, layerDiags...)
		maps.Copy(attrs, layerAttrs)
	}

	return attrs, diags
}

func (b *mergedBody) MissingItemRange() hcl.Range {
	return b.layers[len(b.layers)-1].MissingItemRange()
}

// mergeBlocks combines the blocks of each layer, ordered from the lowest to
// the highest precedence, into one list in which every block type and label
// combination appears once.
func mergeBlocks(layers [][]*hcl.Block) ([]*hcl.Block, hcl.Diagnostics) {
	type entry struct {
		block  *hcl.Block
		bodies []hcl.Body
	}

	var diags hcl.Diagnostics
	var order []string
	entries := map[string]*entry{}

	for _, blocks := range layers {
		seen := map[string]*hcl.Block{}
		for _, block := range blocks {
			key := blockKey(block)
			if prev, ok := seen[key]; ok {
				diags = append(diags, duplicateBlockDiag(block, prev))
				continue
			}
			seen[key] = block

			if singletonBlocks[block.Type] {
				for otherKey, other := range entries {
					if other.block.Type == block.Type && otherKey != key {
						delete(entries, otherKey)
					}
				}
			}

			if existing, ok := entries[key]; ok {
				existing.bodies = append(existing.bodies, block.Body)
				// The highest layer's header is kept so that diagnostics
				// about the merged block point at the most specific
				// definition.
				existing.block = block
				continue
			}

			entries[key] = &entry{block: block, bodies: []hcl.Body{block.Body}}
			order = append(order, key)
		}
	}

	merged := make([]*hcl.Block, 0, len(entries))
	for _, key := range order {
		e, ok := entries[key]
		if !ok {
			continue
		}
		// A key that was replaced and later reintroduced must not appear
		// twice in the result.
		delete(entries, key)

		block := *e.block
		block.Body = mergeBodies(e.bodies...)
		merged = append(merged, &block)
	}

	return merged, diags
}

// checkDuplicateBlocks reports blocks of a single layer that share a type and
// labels, which the layering rules cannot give a meaning to.
func checkDuplicateBlocks(blocks []*hcl.Block) hcl.Diagnostics {
	var diags hcl.Diagnostics
	seen := map[string]*hcl.Block{}
	for _, block := range blocks {
		key := blockKey(block)
		if singletonBlocks[block.Type] {
			key = block.Type
		}
		if prev, ok := seen[key]; ok {
			diags = append(diags, duplicateBlockDiag(block, prev))
			continue
		}
		seen[key] = block
	}

	return diags
}

func blockKey(block *hcl.Block) string {
	return block.Type + "\x00" + strings.Join(block.Labels, "\x00")
}

func duplicateBlockDiag(block, prev *hcl.Block) *hcl.Diagnostic {
	return &hcl.Diagnostic{
		Severity: hcl.DiagError,
		Summary:  "Duplicate block",
		Detail: fmt.Sprintf(
			"Only one %s block is allowed here. Another one was already defined at %s.",
			blockName(block), prev.DefRange,
		),
		Subject: block.DefRange.Ptr(),
	}
}

func blockName(block *hcl.Block) string {
	if singletonBlocks[block.Type] || len(block.Labels) == 0 {
		return fmt.Sprintf("%q", block.Type)
	}

	return fmt.Sprintf("%q %q", block.Type, strings.Join(block.Labels, " "))
}

func relaxSchema(schema *hcl.BodySchema) *hcl.BodySchema {
	relaxed := &hcl.BodySchema{
		Attributes: make([]hcl.AttributeSchema, len(schema.Attributes)),
		Blocks:     schema.Blocks,
	}
	for i, attr := range schema.Attributes {
		attr.Required = false
		relaxed.Attributes[i] = attr
	}

	return relaxed
}
