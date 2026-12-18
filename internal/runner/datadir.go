package runner

import (
	"fmt"
	"path/filepath"
	"slices"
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
// --reconfigure, works on the state of another stack. Separate runs share
// the folder just the same, so the error asks for a folder per stack, or a
// value per job.
func checkDataDirs(instances []*config.Instance, stacksDir string, environOf func(*config.Instance) []string, base map[string]string, display func(string) string) error {
	users := map[string][]*config.Instance{}
	var shared []string
	for _, inst := range instances {
		dir := filepath.Join(stacksDir, filepath.FromSlash(inst.Dir))
		data := dataDir(dir, environOf(inst))
		if len(users[data]) == 1 {
			shared = append(shared, data)
		}
		users[data] = append(users[data], inst)
	}
	if len(shared) == 0 {
		return nil
	}

	var lines, layers []string
	for _, data := range shared {
		var ids []string
		for _, inst := range users[data] {
			ids = append(ids, inst.ID)
			// The base environment wins over environment blocks.
			if _, ok := base[dataDirVar]; ok {
				continue
			}
			if layer := environmentLayer(inst, dataDirVar); layer != "" && !slices.Contains(layers, layer) {
				layers = append(layers, layer)
			}
		}
		lines = append(lines, fmt.Sprintf("%s for %s", display(data), strings.Join(ids, ", ")))
	}

	subject := dataDirVar
	switch len(layers) {
	case 0:
	case 1:
		subject += ", set in the environment block of " + layers[0] + ","
	default:
		subject += ", set in the environment blocks of " + strings.Join(layers[:len(layers)-1], ", ") + " and " + layers[len(layers)-1] + ","
	}

	return fmt.Errorf("%s makes stack instances share the data folder %s, which holds the backend configuration and modules of one stack; set it to a path inside each stack folder, such as .terraform-ci, or run the instances in separate jobs, each with its own %s", subject, strings.Join(lines, "; "), dataDirVar)
}

// environmentLayer returns the layer whose environment block sets an
// environment variable of an instance, such as defaults or stack "app", or
// "" when none does.
func environmentLayer(inst *config.Instance, name string) string {
	if _, ok := inst.Environment[name]; !ok {
		return ""
	}
	for _, s := range inst.Settings {
		if len(s.Path) == 2 && s.Path[0] == "environment" && s.Path[1] == name {
			return s.Definition.Layer
		}
	}

	return ""
}
