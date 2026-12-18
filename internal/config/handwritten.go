package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
)

// GeneratedConfigFile is the file in every stack folder that OpenCurdle
// generates an instance's OpenTofu configuration into. It is never
// hand-written.
const GeneratedConfigFile = "config.tf.json"

// handwrittenBackend is a backend or cloud block in a hand-written file of a
// stack folder.
type handwrittenBackend struct {
	// block is "backend" or "cloud".
	block string

	// file is the file's name, and line the block's line in it.
	file string
	line int

	// override is whether file is an override file, which OpenTofu merges
	// into the generated configuration instead of rejecting a second
	// backend.
	override bool
}

// checkReads reports instances that read the outputs of an instance whose
// backend the generated terraform_remote_state cannot read: one that a
// hand-written file sets, and one with labelled blocks.
//
// OpenCurdle can only configure terraform_remote_state for a backend it
// knows. For an instance without one it reads the local state in the
// instance's folder, which a stack with its own backend does not write, or
// which is stale after the state was migrated. The check looks at the stack
// folders, the only place such a backend is written down, so it runs while
// loading: that reports the error at the reference that reads the outputs,
// and every command rejects it alike.
//
// terraform_remote_state takes the backend's configuration as an object,
// where nested blocks become attributes, which cannot hold labels.
func (st *state) checkReads(cfg *Config) {
	byID := map[string]*Instance{}
	for _, inst := range cfg.Instances {
		byID[inst.ID] = inst
	}

	// A labelled block usually comes from a layer that several instances
	// share, so the error names no instance and is reported once for all of
	// them.
	var labelled instanceDiags

	found := map[string]*handwrittenBackend{}
	for _, inst := range cfg.Instances {
		for _, read := range inst.Reads {
			other := byID[read.Instance]
			if other == nil {
				continue
			}
			if other.Backend != nil {
				if block := labelledBlock(other.Backend.Config); block != nil {
					rng := read.Range
					labelled.add(inst.ID, hcl.Diagnostics{{
						Severity: hcl.DiagError,
						Summary:  "Backend cannot be read",
						Detail: fmt.Sprintf("The outputs read here come from a stack instance whose backend has the block %q with labels, at %s. OpenCurdle reads outputs through terraform_remote_state, whose config cannot hold labelled blocks.",
							block.Type, block.DeclRange),
						Subject: &rng,
					}})
				}
			}

			hw, ok := found[other.ID]
			if !ok {
				hw = findHandwrittenBackend(filepath.Join(cfg.StacksDir, filepath.FromSlash(other.Dir)), cfg.Tool.Name)
				found[other.ID] = hw
			}
			// A second backend in an ordinary file is an error that OpenTofu
			// reports itself, but one in an override file replaces the
			// backend set in OpenCurdle without a word, so only that one is
			// a mistake to catch here.
			if hw == nil || (other.Backend != nil && !hw.override) {
				continue
			}

			rng := read.Range
			if other.Backend != nil {
				st.errorf(&rng, "Backend not set in OpenCurdle",
					"The stack instance %s reads outputs of %s, whose backend set in OpenCurdle is replaced by a hand-written %s block in the override file %s, line %d, of the folder %s. OpenTofu merges override files into the generated configuration, so the state moves while terraform_remote_state still reads it from the backend set in OpenCurdle. Change the backend in the OpenCurdle configuration instead, and remove the block from the override file.",
					inst.ID, other.ID, hw.block, hw.file, hw.line, other.Dir)
				continue
			}
			st.errorf(&rng, "Backend not set in OpenCurdle",
				"The stack instance %s reads outputs of %s, whose state is configured by a hand-written %s block in %s, line %d, of the folder %s. OpenCurdle reads outputs through a terraform_remote_state that it can only configure for a backend it knows. Set the backend in the OpenCurdle configuration instead, with a backend block in a layer of %s, and remove the hand-written block.",
				inst.ID, other.ID, hw.block, hw.file, hw.line, other.Dir, other.ID)
		}
	}
	st.diags = append(st.diags, labelled.result()...)
}

// labelledBlock returns the first block with labels in body, at any depth,
// or nil when there is none.
func labelledBlock(body *Body) *Block {
	if body == nil {
		return nil
	}
	for _, block := range body.Blocks {
		if len(block.Labels) > 0 {
			return block
		}
		if nested := labelledBlock(block.Body); nested != nil {
			return nested
		}
	}

	return nil
}

// HasHandwrittenBackend reports whether a hand-written file in the stack
// folder dir has a backend or cloud block, under the same rules as the
// check of reads.
func HasHandwrittenBackend(dir, tool string) bool {
	return findHandwrittenBackend(dir, tool) != nil
}

// findHandwrittenBackend returns the first backend or cloud block in the
// hand-written files of dir, or nil when there is none. A block in an
// override file is preferred, because it is the one that takes effect even
// when OpenCurdle sets a backend. A folder that does not exist yet, and files
// that cannot be read or parsed, have none: the check only guards against a
// known mistake, and OpenTofu reports broken files itself.
func findHandwrittenBackend(dir, tool string) *handwrittenBackend {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	var first *handwrittenBackend
	parser := hclparse.NewParser()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || name == GeneratedConfigFile || ignoredByTool(name) {
			continue
		}

		ext := configFileExt(name, tool)
		var file *hcl.File
		var diags hcl.Diagnostics
		switch ext {
		case ".tf", ".tofu":
			file, diags = parser.ParseHCLFile(filepath.Join(dir, name))
		case ".tf.json", ".tofu.json":
			file, diags = parser.ParseJSONFile(filepath.Join(dir, name))
		default:
			continue
		}
		if file == nil || diags.HasErrors() {
			continue
		}

		hw := backendBlock(file.Body)
		if hw == nil {
			continue
		}
		hw.file = name
		hw.override = isOverrideFile(name, ext)
		if hw.override {
			return hw
		}
		if first == nil {
			first = hw
		}
	}

	return first
}

// configFileExt returns the extension that makes name a configuration file
// of tool, or "" when the tool does not read it. Only OpenTofu reads the
// .tofu variants.
func configFileExt(name, tool string) string {
	exts := []string{".tf", ".tf.json"}
	if tool == ToolOpenTofu {
		exts = append(exts, ".tofu", ".tofu.json")
	}
	for _, ext := range exts {
		if strings.HasSuffix(name, ext) {
			return ext
		}
	}

	return ""
}

// isOverrideFile reports whether OpenTofu and Terraform treat a configuration
// file with the extension ext as an override file: one named override, or
// whose name ends in _override, before the extension.
func isOverrideFile(name, ext string) bool {
	base := strings.TrimSuffix(name, ext)
	return base == "override" || strings.HasSuffix(base, "_override")
}

// ignoredByTool reports whether OpenTofu and Terraform skip a file in a
// module folder, as they do with hidden files and editor backups.
func ignoredByTool(name string) bool {
	return strings.HasPrefix(name, ".") ||
		strings.HasSuffix(name, "~") ||
		(strings.HasPrefix(name, "#") && strings.HasSuffix(name, "#"))
}

var (
	terraformBlockSchema = &hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{{Type: "terraform"}}}
	backendBlockSchema   = &hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{
		{Type: "backend", LabelNames: []string{"type"}},
		{Type: "cloud"},
	}}
)

// backendBlock returns the first backend or cloud block in the terraform
// blocks of a file's body, or nil. Blocks that do not match the schema, such
// as a backend without a type, are skipped rather than reported, because
// OpenTofu reports them itself.
func backendBlock(body hcl.Body) *handwrittenBackend {
	content, _, _ := body.PartialContent(terraformBlockSchema)
	if content == nil {
		return nil
	}
	for _, tf := range content.Blocks {
		inner, _, _ := tf.Body.PartialContent(backendBlockSchema)
		if inner != nil && len(inner.Blocks) > 0 {
			block := inner.Blocks[0]
			return &handwrittenBackend{block: block.Type, line: block.DefRange.Start.Line}
		}
	}

	return nil
}
