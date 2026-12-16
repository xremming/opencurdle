#!/bin/sh
# Prints the tool variants that the e2e-versions workflow runs the end-to-end
# tests with, as a JSON array for a GitHub Actions matrix:
#
# - the latest patch release of the three newest minor versions of OpenTofu
#   and of Terraform,
# - and the newest prerelease of each, when it leads to a release newer than
#   every stable one.
#
# Prereleases are marked "next": their failures show what the coming release
# breaks, but do not fail CI, since nobody can use it yet.
# OpenTofu's releases are read through the GitHub API, which needs gh to be
# signed in, or GH_TOKEN in CI.
#
# The script fails when a list of versions cannot be read, rather than print
# fewer variants: a matrix that silently loses a tool, or ends up empty, looks
# like a passing or broken workflow instead of a failed lookup.
set -eu

# retry runs a command up to three times, since the APIs drop a request now
# and then.
retry() {
  for attempt in 1 2 3; do
    if "$@"; then
      return 0
    fi
    echo "Attempt $attempt of 3 to run $1 failed." >&2
    [ "$attempt" = 3 ] || sleep $((attempt * 5))
  done
  return 1
}

tofu_versions() {
  gh api 'repos/opentofu/opentofu/releases?per_page=100' \
    --jq '.[] | select(.draft | not) | .tag_name | ltrimstr("v")'
}

terraform_versions() {
  # The download and the parsing are separate steps, because sh has no
  # pipefail to report a failed download inside a pipeline. retry runs this
  # inside an if, where set -e does not apply, so the failure is returned.
  index=$(curl -fsSL https://releases.hashicorp.com/terraform/index.json) || return 1
  printf '%s\n' "$index" | jq -r '.versions | keys[]'
}

# read_versions reads the versions of the tool named by $1 with the function
# named by $2, and fails when there are none.
read_versions() {
  if ! versions=$(retry "$2"); then
    echo "Cannot read the versions of $1." >&2
    return 1
  fi
  if [ -z "$versions" ]; then
    echo "Found no versions of $1." >&2
    return 1
  fi
  printf '%s\n' "$versions"
}

# variants reads the versions of the tool named by $1 and prints one line per
# variant: its CURDLE_E2E_TOOLS entry and whether it is a next variant.
variants() {
  versions=$(sort -V)
  stable=$(printf '%s\n' "$versions" | grep -E '^[0-9]+\.[0-9]+\.[0-9]+$' || true)
  if [ -z "$stable" ]; then
    echo "Found no stable versions of $1." >&2
    return 1
  fi
  for minor in $(printf '%s\n' "$stable" | cut -d. -f1,2 | uniq | tail -n 3); do
    latest=$(printf '%s\n' "$stable" | awk -F. -v minor="$minor" '$1 "." $2 == minor' | tail -n 1)
    echo "$1@$latest false"
  done

  newest=$(printf '%s\n' "$stable" | tail -n 1)
  prerelease=$(printf '%s\n' "$versions" | grep -E '^[0-9]+\.[0-9]+\.[0-9]+-' | tail -n 1 || true)
  core=${prerelease%%-*}
  if [ -n "$prerelease" ] && [ "$core" != "$newest" ] &&
    [ "$(printf '%s\n%s\n' "$newest" "$core" | sort -V | tail -n 1)" = "$core" ]; then
    echo "$1@$prerelease true"
  fi
}

# Every step's output is kept in a variable, so that set -e stops the script
# at the first failure; in a pipeline only the last command's status counts.
tofu=$(read_versions OpenTofu tofu_versions)
terraform=$(read_versions Terraform terraform_versions)
tofu_variants=$(printf '%s\n' "$tofu" | variants tofu)
terraform_variants=$(printf '%s\n' "$terraform" | variants terraform)
lines=$(printf '%s\n%s\n' "$tofu_variants" "$terraform_variants")

printf '%s\n' "$lines" | jq -cnR '[inputs | split(" ") | {tools: .[0], next: (.[1] == "true")}]'
