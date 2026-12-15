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
set -eu

tofu_versions() {
  gh api 'repos/opentofu/opentofu/releases?per_page=100' \
    --jq '.[] | select(.draft | not) | .tag_name | ltrimstr("v")'
}

terraform_versions() {
  curl -fsSL https://releases.hashicorp.com/terraform/index.json |
    jq -r '.versions | keys[]'
}

# variants reads the versions of the tool named by $1 and prints one line per
# variant: its CURDLE_E2E_TOOLS entry and whether it is a next variant.
variants() {
  versions=$(sort -V)
  stable=$(printf '%s\n' "$versions" | grep -E '^[0-9]+\.[0-9]+\.[0-9]+$')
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

{
  tofu_versions | variants tofu
  terraform_versions | variants terraform
} | jq -cnR '[inputs | split(" ") | {tools: .[0], next: (.[1] == "true")}]'
