// Command releasenotes prints the upgrade notes of a release from
// CHANGELOG.md, which the release workflow passes to GoReleaser as the
// header of the GitHub release, above the list of commits. It fails when the
// repository is not ready to release the tag, such as when the CI guide
// still pins the previous release, so that a forgotten step stops the
// release before anything is published.
//
// Run it from the root of the repository with the tag to release:
//
//	go run ./scripts/releasenotes v0.1.0
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	changelogFile = "CHANGELOG.md"

	// ciGuide tells users to pin a version of OpenCurdle, which has to be
	// the latest release: an older one may lack the flags the guide uses,
	// and a newer one does not exist.
	ciGuide = "docs/src/content/docs/guides/continuous-integration.md"

	// unreleased is the title of the changelog section that collects the
	// notes of the changes since the latest release.
	unreleased = "Unreleased"
)

// versionPattern matches a semantic version without build metadata, as in
// the tags of releases without their "v".
var versionPattern = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

// pinPattern matches the version of OpenCurdle in a mise.toml.
var pinPattern = regexp.MustCompile(`"github:xremming/opencurdle" = "([^"]*)"`)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: releasenotes <tag>")
		os.Exit(2)
	}

	notes, err := releaseNotes(".", os.Args[1])
	if err != nil {
		fmt.Fprintf(os.Stderr, "releasenotes: %v\n", err)
		os.Exit(1)
	}

	fmt.Print(notes)
}

// section is a level-2 section of the changelog.
type section struct {
	title string

	// body is the text up to the next level-2 heading, without the blank
	// lines around it.
	body string
}

// releaseNotes checks that the repository in root is ready to release tag
// and returns the release's upgrade notes as Markdown.
func releaseNotes(root, tag string) (string, error) {
	version, ok := strings.CutPrefix(tag, "v")
	if !ok || !versionPattern.MatchString(version) {
		return "", fmt.Errorf("tag %q is not a version such as v0.1.0", tag)
	}

	data, err := os.ReadFile(filepath.Join(root, changelogFile))
	if err != nil {
		return "", err
	}
	sections := parseChangelog(string(data))

	// A prerelease, such as v0.2.0-rc.1, previews the notes collected so
	// far. They move under a version only for the release itself, so that
	// later prereleases and the release find them where they were. The
	// guide keeps pinning the latest release, which people should use.
	if strings.Contains(version, "-") {
		return formatNotes(findSection(sections, unreleased)), nil
	}

	if pending := findSection(sections, unreleased); pending != "" {
		return "", fmt.Errorf("%s still has notes under %q; move them into a section %q", changelogFile, "## "+unreleased, "## "+version)
	}

	latest := latestRelease(sections)
	if latest == nil || latest.title != version {
		return "", fmt.Errorf("%s has no section %q above the notes of earlier releases", changelogFile, "## "+version)
	}
	if latest.body == "" {
		return "", fmt.Errorf("the section %q of %s is empty; say there that upgrading needs no steps, if it does not", "## "+version, changelogFile)
	}

	if err := checkPin(root, version); err != nil {
		return "", err
	}

	return formatNotes(latest.body), nil
}

// checkPin checks that every version of OpenCurdle that the CI guide pins
// is version.
func checkPin(root, version string) error {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(ciGuide)))
	if err != nil {
		return err
	}

	pins := pinPattern.FindAllStringSubmatch(string(data), -1)
	if len(pins) == 0 {
		return fmt.Errorf("%s pins no version of OpenCurdle", ciGuide)
	}
	for _, pin := range pins {
		if pin[1] != version {
			return fmt.Errorf("%s pins OpenCurdle %s; bump the pin to %s", ciGuide, pin[1], version)
		}
	}

	return nil
}

// parseChangelog splits a changelog into its level-2 sections, in order. A
// heading inside a fenced code block is part of the block.
func parseChangelog(changelog string) []section {
	var (
		sections []section
		body     []string
		inFence  bool
	)
	flush := func() {
		if len(sections) > 0 {
			sections[len(sections)-1].body = strings.TrimSpace(strings.Join(body, "\n"))
		}
		body = nil
	}

	for line := range strings.Lines(changelog) {
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(strings.TrimLeft(line, " "), "```") {
			inFence = !inFence
		}
		if title, ok := strings.CutPrefix(line, "## "); ok && !inFence {
			flush()
			sections = append(sections, section{title: strings.TrimSpace(title)})
			continue
		}
		body = append(body, line)
	}
	flush()

	return sections
}

// findSection returns the body of the section with the given title, or ""
// if there is none.
func findSection(sections []section, title string) string {
	for _, s := range sections {
		if s.title == title {
			return s.body
		}
	}

	return ""
}

// latestRelease returns the section of the newest release, the first one
// after the unreleased notes, or nil if the changelog has none.
func latestRelease(sections []section) *section {
	for i := range sections {
		if sections[i].title != unreleased {
			return &sections[i]
		}
	}

	return nil
}

// formatNotes gives the notes a heading of their own, above the list of
// commits that GoReleaser adds under "Changelog".
func formatNotes(body string) string {
	if body == "" {
		return ""
	}

	return "## Upgrade notes\n\n" + body + "\n"
}
