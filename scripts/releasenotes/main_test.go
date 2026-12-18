package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeRepo writes a changelog and a CI guide into a temporary repository
// and returns the repository's root.
func writeRepo(t *testing.T, changelog, guide string) string {
	t.Helper()

	root := t.TempDir()
	files := map[string]string{changelogFile: changelog, ciGuide: guide}
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

// guidePinning returns a CI guide that pins the given version.
func guidePinning(version string) string {
	return "Pin it:\n\n```toml\n[tools]\n\"github:xremming/opencurdle\" = \"" + version + "\"\n```\n"
}

const released = `# Changelog

Intro.

## Unreleased

## 0.2.0

Run curdle generate.

### Configuration

- A change.

` + "```console\n## not a heading\n```" + `

## 0.1.0

Older notes.
`

func TestReleaseNotes(t *testing.T) {
	tests := []struct {
		name      string
		changelog string
		guide     string
		tag       string
		want      string
		wantErr   string
	}{
		{
			name:      "release",
			changelog: released,
			tag:       "v0.2.0",
			want: "## Upgrade notes\n\nRun curdle generate.\n\n### Configuration\n\n- A change.\n\n" +
				"```console\n## not a heading\n```\n",
		},
		{
			name:      "notes left under unreleased",
			changelog: strings.Replace(released, "## Unreleased\n", "## Unreleased\n\n- New.\n", 1),
			tag:       "v0.2.0",
			wantErr:   `CHANGELOG.md still has notes under "## Unreleased"; move them into a section "## 0.2.0"`,
		},
		{
			name:      "notes not moved under the version",
			changelog: released,
			tag:       "v0.3.0",
			wantErr:   `CHANGELOG.md has no section "## 0.3.0" above the notes of earlier releases`,
		},
		{
			name:      "an older version",
			changelog: released,
			tag:       "v0.1.0",
			wantErr:   `CHANGELOG.md has no section "## 0.1.0" above the notes of earlier releases`,
		},
		{
			name:      "no release yet",
			changelog: "# Changelog\n\n## Unreleased\n",
			tag:       "v0.1.0",
			wantErr:   `CHANGELOG.md has no section "## 0.1.0" above the notes of earlier releases`,
		},
		{
			name:      "empty release",
			changelog: "# Changelog\n\n## Unreleased\n\n## 0.1.0\n\n## 0.0.1\n\nOld.\n",
			tag:       "v0.1.0",
			wantErr:   `the section "## 0.1.0" of CHANGELOG.md is empty; say there that upgrading needs no steps, if it does not`,
		},
		{
			name:      "prerelease",
			changelog: strings.Replace(released, "## Unreleased\n", "## Unreleased\n\n- New.\n", 1),
			tag:       "v0.3.0-rc.1",
			want:      "## Upgrade notes\n\n- New.\n",
		},
		{
			name:      "prerelease without notes",
			changelog: released,
			tag:       "v0.3.0-rc.1",
			want:      "",
		},
		{
			name:      "pin not bumped",
			changelog: released,
			guide:     guidePinning("0.1.0"),
			tag:       "v0.2.0",
			wantErr:   ciGuide + " pins OpenCurdle 0.1.0; bump the pin to 0.2.0",
		},
		{
			name:      "one of two pins not bumped",
			changelog: released,
			guide:     guidePinning("0.2.0") + guidePinning("0.1.0"),
			tag:       "v0.2.0",
			wantErr:   ciGuide + " pins OpenCurdle 0.1.0; bump the pin to 0.2.0",
		},
		{
			name:      "no pin",
			changelog: released,
			guide:     "No pin here.\n",
			tag:       "v0.2.0",
			wantErr:   ciGuide + " pins no version of OpenCurdle",
		},
		{
			name:      "prerelease keeps the pin of the latest release",
			changelog: released,
			guide:     guidePinning("0.2.0"),
			tag:       "v0.3.0-rc.1",
			want:      "",
		},
		{
			name:      "tag without v",
			changelog: released,
			tag:       "0.2.0",
			wantErr:   `tag "0.2.0" is not a version such as v0.1.0`,
		},
		{
			name:      "tag that is not a version",
			changelog: released,
			tag:       "v0.2",
			wantErr:   `tag "v0.2" is not a version such as v0.1.0`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.guide == "" {
				tt.guide = guidePinning(strings.TrimPrefix(tt.tag, "v"))
			}
			got, err := releaseNotes(writeRepo(t, tt.changelog, tt.guide), tt.tag)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("got error %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got notes\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

// TestChangelog checks that the repository's own changelog has the shape
// that releaseNotes reads: the unreleased notes first, then a section per
// release, newest first.
func TestChangelog(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", changelogFile))
	if err != nil {
		t.Fatal(err)
	}

	sections := parseChangelog(string(data))
	if len(sections) == 0 || sections[0].title != unreleased {
		t.Fatalf("the first section of %s is not %q", changelogFile, "## "+unreleased)
	}
	for _, s := range sections[1:] {
		if !versionPattern.MatchString(s.title) || strings.Contains(s.title, "-") {
			t.Errorf("section %q of %s is not a released version such as 0.1.0", "## "+s.title, changelogFile)
		}
	}
}

// TestCIGuidePinsLatestRelease keeps the CI guide's pin in step with the
// changelog between releases, so that moving the notes under a new version
// without bumping the pin fails before the tag is pushed.
func TestCIGuidePinsLatestRelease(t *testing.T) {
	root := filepath.Join("..", "..")
	data, err := os.ReadFile(filepath.Join(root, changelogFile))
	if err != nil {
		t.Fatal(err)
	}

	latest := latestRelease(parseChangelog(string(data)))
	if latest == nil {
		t.Fatalf("%s has no release", changelogFile)
	}
	if err := checkPin(root, latest.title); err != nil {
		t.Error(err)
	}
}
