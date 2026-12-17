package config

import (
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
}

// checkReadBackends reports instances that read the outputs of an instance
// whose backend a hand-written file sets. Outputs are read through a
// generated terraform_remote_state, which OpenCurdle can only configure for a
// backend it knows. For an instance without one it reads the local state in
// the instance's folder, which a stack with its own backend does not write,
// or which is stale after the state was migrated.
//
// The check looks at the stack folders, the only place the backend is
// written down, so it runs while loading: that reports the error at the
// reference that reads the outputs, and every command rejects it alike.
func (st *state) checkReadBackends(cfg *Config) {
	byID := map[string]*Instance{}
	for _, inst := range cfg.Instances {
		byID[inst.ID] = inst
	}

	found := map[string]*handwrittenBackend{}
	for _, inst := range cfg.Instances {
		for _, read := range inst.Reads {
			other := byID[read.Instance]
			if other == nil || other.Backend != nil {
				continue
			}

			hw, ok := found[other.ID]
			if !ok {
				hw = findHandwrittenBackend(filepath.Join(cfg.StacksDir, filepath.FromSlash(other.Dir)), cfg.Tool.Name)
				found[other.ID] = hw
			}
			if hw == nil {
				continue
			}

			rng := read.Range
			st.errorf(&rng, "Backend not set in OpenCurdle",
				"The stack instance %s reads outputs of %s, whose state is configured by a hand-written %s block in %s, line %d, of the folder %s. OpenCurdle reads outputs through a terraform_remote_state that it can only configure for a backend it knows. Set the backend in the OpenCurdle configuration instead, with a backend block in a layer of %s, and remove the hand-written block.",
				inst.ID, other.ID, hw.block, hw.file, hw.line, other.Dir, other.ID)
		}
	}
}

// findHandwrittenBackend returns the first backend or cloud block in the
// hand-written files of dir, or nil when there is none. A folder that does
// not exist yet, and files that cannot be read or parsed, have none: the
// check only guards against a known mistake, and OpenTofu reports broken
// files itself.
func findHandwrittenBackend(dir, tool string) *handwrittenBackend {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	parser := hclparse.NewParser()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || name == GeneratedConfigFile || ignoredByTool(name) {
			continue
		}

		var file *hcl.File
		var diags hcl.Diagnostics
		switch {
		case strings.HasSuffix(name, ".tf"), tool == ToolOpenTofu && strings.HasSuffix(name, ".tofu"):
			file, diags = parser.ParseHCLFile(filepath.Join(dir, name))
		case strings.HasSuffix(name, ".tf.json"), tool == ToolOpenTofu && strings.HasSuffix(name, ".tofu.json"):
			file, diags = parser.ParseJSONFile(filepath.Join(dir, name))
		default:
			continue
		}
		if file == nil || diags.HasErrors() {
			continue
		}

		if hw := backendBlock(file.Body); hw != nil {
			hw.file = name
			return hw
		}
	}

	return nil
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
