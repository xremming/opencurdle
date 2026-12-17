package runner

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/xremming/opencurdle/internal/config"
)

// workspaceVar selects the workspace that OpenTofu and Terraform use.
const workspaceVar = "TF_WORKSPACE"

// checkWorkspaceVar rejects a base environment that selects a workspace other
// than the default one. Every stack instance has a single state, and the
// generated configuration reads the outputs of other stacks from their
// default workspace, so a stack run in another workspace would quietly
// combine two states.
func checkWorkspaceVar(env map[string]string) error {
	if name := env[workspaceVar]; name != "" && name != "default" {
		return fmt.Errorf("%s selects the workspace %q, but every stack instance uses only the default workspace, which the outputs of other stacks are read from; unset %s", workspaceVar, name, workspaceVar)
	}

	return nil
}

// checkSelectedWorkspace rejects a stack folder in which "tofu workspace
// select" chose a workspace other than the default one, for the same reason
// as checkWorkspaceVar. The tools record the choice in the environment file
// of their data folder.
func checkSelectedWorkspace(inst *config.Instance, tool config.Tool, dir string, environ []string, display func(string) string) error {
	dataDir := ".terraform"
	workspace := ""
	for _, kv := range environ {
		if value, ok := strings.CutPrefix(kv, "TF_DATA_DIR="); ok && value != "" {
			dataDir = value
		}
		if value, ok := strings.CutPrefix(kv, workspaceVar+"="); ok {
			workspace = value
		}
	}
	// TF_WORKSPACE wins over the selection, and checkWorkspaceVar lets it
	// name only the default workspace.
	if workspace != "" {
		return nil
	}
	if !filepath.IsAbs(dataDir) {
		dataDir = filepath.Join(dir, dataDir)
	}

	content, err := os.ReadFile(filepath.Join(dataDir, "environment"))
	if err != nil {
		// Without the file, the tools use the default workspace.
		return nil
	}
	name := strings.TrimSpace(string(content))
	if name == "" || name == "default" || initializedForCloud(dataDir) {
		return nil
	}

	return fmt.Errorf("stack instance %s: the workspace %q is selected in %s, but every stack instance uses only the default workspace, which the outputs of other stacks are read from; run \"%s workspace select default\" there", inst.ID, name, display(dir), tool.Command())
}

// initializedForCloud reports whether the stack of a data folder was
// initialized with a cloud block, which the tools record in the
// terraform.tfstate file of the folder. Its init selects the workspace that
// the block names, since a cloud block has no default workspace, and
// OpenCurdle reads no outputs of a stack whose state a hand-written block
// configures, so no other stack can combine its state with theirs.
func initializedForCloud(dataDir string) bool {
	content, err := os.ReadFile(filepath.Join(dataDir, "terraform.tfstate"))
	if err != nil {
		return false
	}
	var state struct {
		Backend *struct {
			Type string `json:"type"`
		} `json:"backend"`
	}

	return json.Unmarshal(content, &state) == nil && state.Backend != nil && state.Backend.Type == "cloud"
}
