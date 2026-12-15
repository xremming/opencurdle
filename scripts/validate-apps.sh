#!/bin/sh
# Validates every app of the example with OpenTofu. Apps are modules, so they
# are initialized without a backend; providers are shared through a plugin
# cache so that repeated runs do not download them again.
set -eu

: "${TF_PLUGIN_CACHE_DIR:=${XDG_CACHE_HOME:-$HOME/.cache}/opencurdle/tofu-plugins}"
export TF_PLUGIN_CACHE_DIR
mkdir -p "$TF_PLUGIN_CACHE_DIR"

status=0
for app in examples/multi-env/apps/*/; do
  data="$(mktemp -d)"
  # init writes a lock file next to the app; one it creates is removed again,
  # since example apps pin no provider versions.
  had_lock=false
  [ -e "$app.terraform.lock.hcl" ] && had_lock=true
  if ! TF_DATA_DIR="$data" tofu -chdir="$app" init -backend=false -input=false -no-color >"$data/init.log" 2>&1; then
    echo "Failed to initialize $app:"
    cat "$data/init.log"
    status=1
  elif ! TF_DATA_DIR="$data" tofu -chdir="$app" validate -no-color; then
    echo "$app is not valid."
    status=1
  fi
  rm -rf "$data"
  "$had_lock" || rm -f "$app.terraform.lock.hcl"
done

exit "$status"
