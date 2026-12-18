package runner

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/xremming/opencurdle/internal/config"
)

// dataDirVar moves the data folder of OpenTofu and Terraform.
const dataDirVar = "TF_DATA_DIR"

// dataDir returns the folder in which OpenTofu running in dir with environ
// keeps its backend configuration, modules and providers: TF_DATA_DIR,
// relative to dir, or .terraform in dir.
func dataDir(dir string, environ []string) string {
	data := ".terraform"
	// The last value wins, as it does for the process.
	for _, kv := range environ {
		if value, ok := strings.CutPrefix(kv, dataDirVar+"="); ok && value != "" {
			data = value
		}
	}
	if filepath.IsAbs(data) {
		return filepath.Clean(data)
	}

	return filepath.Join(dir, data)
}

// checkDataDirs rejects a run in which two instances would share a data
// folder, as an absolute TF_DATA_DIR makes every instance do. Each init
// would replace the backend configuration and modules of the last one, so
// the second instance fails with a changed backend, or, after
// --reconfigure, works on the state of another stack.
func checkDataDirs(instances []*config.Instance, stacksDir string, environOf func(*config.Instance) []string, display func(string) string) error {
	users := map[string][]string{}
	var shared []string
	for _, inst := range instances {
		dir := filepath.Join(stacksDir, filepath.FromSlash(inst.Dir))
		data := dataDir(dir, environOf(inst))
		if len(users[data]) == 1 {
			shared = append(shared, data)
		}
		users[data] = append(users[data], inst.ID)
	}
	if len(shared) == 0 {
		return nil
	}

	var lines []string
	for _, data := range shared {
		lines = append(lines, fmt.Sprintf("%s for %s", display(data), strings.Join(users[data], ", ")))
	}

	return fmt.Errorf("TF_DATA_DIR makes stack instances share the data folder %s, which holds the backend configuration and modules of one stack; set it to a relative path, such as .terraform-ci, or run the instances one at a time", strings.Join(lines, "; "))
}
