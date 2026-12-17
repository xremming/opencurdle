package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/rogpeppe/go-internal/txtar"
)

// variant is one OpenTofu or Terraform binary that the scripts which use a
// tool run with.
type variant struct {
	// name names the variant's subtests, such as "tofu-1.13.11".
	name string

	// tool is "tofu" or "terraform".
	tool string

	// version is the numeric part of the version the binary reports, such
	// as [1 13 11] for "1.13.11" and [1 14 0] for "1.14.0-dev".
	version []int

	// wrapper runs the binary, but only for the commands that leave state
	// alone, so that no script can change infrastructure, even by mistake.
	wrapper string

	// curdleTofu and curdleTerraform are what curdle runs as OpenTofu and
	// as Terraform.
	curdleTofu, curdleTerraform string
}

// misePackages maps the tools to their names in mise.
var misePackages = map[string]string{"tofu": "opentofu", "terraform": "terraform"}

// findVariants enables the variants listed in tools, the value of
// CURDLE_E2E_TOOLS, such as "tofu,tofu@1.11,terraform=/opt/terraform". Real
// tools are opt-in, because they download providers, which makes the tests
// slower and needs the network. The wrappers are written to bin.
func findVariants(bin, tools string) ([]*variant, error) {
	var found []*variant
	seen := map[string]bool{}
	for entry := range strings.SplitSeq(tools, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}

		tool, path, err := resolveTool(entry)
		if err != nil {
			return nil, fmt.Errorf("CURDLE_E2E_TOOLS entry %q: %w", entry, err)
		}
		version, err := toolVersion(path)
		if err != nil {
			return nil, fmt.Errorf("CURDLE_E2E_TOOLS entry %q: %w", entry, err)
		}

		v := &variant{name: tool + "-" + version, tool: tool}
		if seen[v.name] {
			return nil, fmt.Errorf("CURDLE_E2E_TOOLS lists %s twice", v.name)
		}
		seen[v.name] = true
		if v.version, err = parseVersion(version); err != nil {
			return nil, fmt.Errorf("%s reports the version %q: %w", path, version, err)
		}

		dir := filepath.Join(bin, v.name)
		if err := os.Mkdir(dir, 0o755); err != nil {
			return nil, err
		}
		v.wrapper = filepath.Join(dir, tool)
		if err := writeWrapper(v.wrapper, tool, path); err != nil {
			return nil, err
		}

		// A configuration without a terraform block is meant to work with
		// both tools, so curdle runs it with every variant. One with a
		// terraform block must not silently run with OpenTofu.
		v.curdleTofu, v.curdleTerraform = v.wrapper, v.wrapper
		if tool == "tofu" {
			v.curdleTerraform = filepath.Join(dir, "terraform")
			msg := "The configuration asks for Terraform, but this variant runs OpenTofu. Guard the line with [terraform]."
			if err := writeStub(v.curdleTerraform, msg); err != nil {
				return nil, err
			}
		}

		found = append(found, v)
	}

	return found, nil
}

// resolveTool finds the binary of a CURDLE_E2E_TOOLS entry: "tofu" from
// PATH, "tofu@1.11" through mise, or "tofu=/path/to/tofu" explicitly.
func resolveTool(entry string) (tool, path string, err error) {
	name, path, explicit := strings.Cut(entry, "=")
	tool, version, pinned := strings.Cut(name, "@")
	if misePackages[tool] == "" {
		return "", "", fmt.Errorf("the supported tools are tofu and terraform")
	}

	switch {
	case explicit && pinned:
		return "", "", fmt.Errorf("give either a version or a path")
	case explicit:
		if _, err := os.Stat(path); err != nil {
			return "", "", err
		}
	case pinned:
		if path, err = misePath(tool, version); err != nil {
			return "", "", err
		}
	default:
		if path, err = pathTool(tool); err != nil {
			return "", "", err
		}
	}

	path, err = filepath.Abs(path)
	return tool, path, err
}

// misePath installs a version of a tool with mise, unless it is already
// installed, and returns its binary. The version may be a prefix such as
// "1.11", which mise resolves to the latest matching release.
func misePath(tool, version string) (string, error) {
	spec := misePackages[tool] + "@" + version
	install := exec.Command("mise", "install", "--quiet", spec)
	install.Stdout, install.Stderr = os.Stderr, os.Stderr
	if err := install.Run(); err != nil {
		return "", fmt.Errorf("installing %s with mise: %w", spec, err)
	}

	out, err := exec.Command("mise", "which", tool, "--tool", spec).Output()
	if err != nil {
		return "", fmt.Errorf("finding %s with mise: %w", spec, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// pathTool finds a tool in PATH. A mise shim is resolved to the binary it
// runs, because shims pick the version from the working directory, and
// scripts run outside the repository.
func pathTool(tool string) (string, error) {
	path, err := exec.LookPath(tool)
	if err != nil {
		return "", fmt.Errorf("%s is not installed: %w", tool, err)
	}
	if strings.Contains(filepath.ToSlash(path), "/mise/shims/") {
		out, err := exec.Command("mise", "which", tool).Output()
		if err != nil {
			return "", fmt.Errorf("resolving the mise shim of %s: %w", tool, err)
		}
		path = strings.TrimSpace(string(out))
	}
	return path, nil
}

// toolVersion asks a binary for its version. OpenTofu reports it under the
// same key as Terraform.
func toolVersion(path string) (string, error) {
	out, err := exec.Command(path, "version", "-json").Output()
	if err != nil {
		return "", fmt.Errorf("running %s version: %w", path, err)
	}
	var info struct {
		Version string `json:"terraform_version"`
	}
	if err := json.Unmarshal(out, &info); err != nil {
		return "", fmt.Errorf("reading the version of %s: %w", path, err)
	}
	if info.Version == "" {
		return "", fmt.Errorf("%s reports no version", path)
	}
	return info.Version, nil
}

// parseVersion returns the numeric part of a version. A prerelease or
// development build such as "1.14.0-beta1" counts as the release it leads to,
// so that it runs the steps written for that release.
func parseVersion(s string) ([]int, error) {
	core, _, _ := strings.Cut(strings.TrimPrefix(s, "v"), "-")
	core, _, _ = strings.Cut(core, "+")
	var version []int
	for part := range strings.SplitSeq(core, ".") {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("want numbers separated by dots, such as 1.10")
		}
		version = append(version, n)
	}
	return version, nil
}

// compareVersions compares two versions part by part. Missing parts count as
// zero, so 1.10 equals 1.10.0.
func compareVersions(a, b []int) int {
	for i := range max(len(a), len(b)) {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x - y
		}
	}
	return 0
}

// condition evaluates a script condition for v, which is nil outside a
// variant:
//
//   - [tool] is true in every variant.
//   - [tofu] and [terraform] are true in the variants of that tool.
//   - [tofu:>=1.13] and [tofu:<1.13] also require a version, which is
//     compared with the variant's, and likewise for Terraform.
func (v *variant) condition(cond string) (bool, error) {
	tool, constraint, versioned := strings.Cut(cond, ":")
	switch {
	case tool == "tool" && !versioned:
		return v != nil, nil
	case misePackages[tool] == "":
		return false, fmt.Errorf("unknown condition %q", cond)
	case !versioned:
		return v != nil && v.tool == tool, nil
	}

	// The constraint is checked even where it does not apply, so that a
	// mistake fails every run instead of silently skipping the line.
	var op string
	for _, candidate := range []string{">=", "<"} {
		if rest, ok := strings.CutPrefix(constraint, candidate); ok {
			op, constraint = candidate, rest
			break
		}
	}
	want, err := parseVersion(constraint)
	if op == "" || err != nil {
		return false, fmt.Errorf("condition %q: want a version constraint such as %s:>=1.10 or %s:<1.10", cond, tool, tool)
	}
	if v == nil || v.tool != tool {
		return false, nil
	}

	cmp := compareVersions(v.version, want)
	if op == ">=" {
		return cmp >= 0, nil
	}
	return cmp < 0, nil
}

// toolLine matches a script line that needs a tool: one with a tool
// condition, or one that runs tf.
var toolLine = regexp.MustCompile(`\[\s*!?\s*(?:tool|tofu|terraform)\b|^(?:\[[^\]]*\]\s*)*(?:!\s*)?tf(?:\s|$)`)

// usesTool reports whether a script has a line that needs a tool, and so
// runs once per variant.
func usesTool(file string) (bool, error) {
	archive, err := txtar.ParseFile(file)
	if err != nil {
		return false, err
	}
	lines := bufio.NewScanner(bytes.NewReader(archive.Comment))
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if !strings.HasPrefix(line, "#") && toolLine.MatchString(line) {
			return true, nil
		}
	}
	return false, lines.Err()
}

// safeCommands are the commands of OpenTofu and Terraform that the wrappers
// let through. They leave state and real infrastructure alone: an allowlist,
// so that a command the tools add later, or one that is easy to overlook,
// such as refresh or test, is refused until someone checks it. init and
// workspace stay, since scripts need them; they change only the work
// folder's backend and which of its states is selected, and the scripts use
// local backends only.
var safeCommands = []string{"console", "fmt", "get", "graph", "init", "metadata", "output", "plan", "providers", "show", "validate", "version", "workspace"}

func writeWrapper(path, tool, binary string) error {
	wrapper := fmt.Sprintf(`#!/bin/sh
# Written by the end-to-end tests, which never change state. The first
# argument that is not a flag, such as -chdir=dir, is the command.
for arg in "$@"; do
  case "$arg" in
    -*) continue ;;
    %s) break ;;
  esac
  echo "The end-to-end tests do not run \"%s $arg\"." >&2
  exit 99
done
exec %s "$@"
`, strings.Join(safeCommands, "|"), tool, shellQuote(binary))
	return os.WriteFile(path, []byte(wrapper), 0o755) //nolint:gosec // The wrapper must be executable.
}

// writeStub writes a script that stands in for a tool that must not run
// and fails with msg.
func writeStub(path, msg string) error {
	stub := fmt.Sprintf("#!/bin/sh\necho %s >&2\nexit 98\n", shellQuote(msg))
	return os.WriteFile(path, []byte(stub), 0o755) //nolint:gosec // The stub must be executable.
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
