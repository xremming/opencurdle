package runner

import (
	"os"
	"path/filepath"
	"regexp"
)

// pluginCacheVar is the environment variable that points OpenTofu, and
// Terraform, at a shared provider plugin cache.
const pluginCacheVar = "TF_PLUGIN_CACHE_DIR"

// pluginCacheDir returns the plugin cache folder that OpenTofu should run
// with, or "" when it should run with its own settings. A cache the user set
// up for OpenTofu themselves is never replaced, since the environment
// variable would take precedence over it.
func pluginCacheDir(configured string, env map[string]string) string {
	if configured == "" {
		return ""
	}
	if _, ok := env[pluginCacheVar]; ok {
		return ""
	}
	if cliConfigSetsPluginCache(env) {
		return ""
	}

	return configured
}

// pluginCacheSetting matches a plugin_cache_dir argument in HCL or JSON. A
// match inside a block or a block comment is a false positive, which only
// means that opencurdle leaves the cache to the user.
var pluginCacheSetting = regexp.MustCompile(`(?m)(^|[{,])\s*"?plugin_cache_dir"?\s*[=:]`)

// cliConfigSetsPluginCache reports whether a CLI configuration file that
// OpenTofu or Terraform may read sets plugin_cache_dir. It checks every file
// either of them reads on any platform, because a missed file would replace
// the user's cache while an extra one is harmless.
func cliConfigSetsPluginCache(env map[string]string) bool {
	for _, file := range cliConfigFiles(env) {
		content, err := os.ReadFile(file)
		if err == nil && pluginCacheSetting.Match(content) {
			return true
		}
	}

	return false
}

func cliConfigFiles(env map[string]string) []string {
	var files, dirs []string
	if file := env["TF_CLI_CONFIG_FILE"]; file != "" {
		files = append(files, file)
	}
	if home := env["HOME"]; home != "" {
		files = append(files, filepath.Join(home, ".tofurc"), filepath.Join(home, ".terraformrc"))
		dirs = append(dirs, filepath.Join(home, ".terraform.d"), filepath.Join(home, ".config", "opentofu"))
	}
	if xdg := env["XDG_CONFIG_HOME"]; xdg != "" {
		dirs = append(dirs, filepath.Join(xdg, "opentofu"))
	}
	if appData := env["APPDATA"]; appData != "" {
		files = append(files, filepath.Join(appData, "tofu.rc"), filepath.Join(appData, "terraform.rc"))
		dirs = append(dirs, filepath.Join(appData, "terraform.d"))
	}

	for _, dir := range dirs {
		files = append(files, filepath.Join(dir, "tofurc"))
		for _, pattern := range []string{"*.tfrc", "*.tfrc.json"} {
			matches, _ := filepath.Glob(filepath.Join(dir, pattern))
			files = append(files, matches...)
		}
	}

	return files
}
