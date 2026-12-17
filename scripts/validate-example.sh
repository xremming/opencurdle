#!/bin/sh
# Validates every app and every generated stack of the example with OpenTofu.
# The stacks are checked with plain tofu, without OpenCurdle, since every
# generated folder must work on its own. Both are initialized without a
# backend, so no state or credentials are needed; providers are shared through
# a plugin cache so that repeated runs do not download them again.
set -eu

: "${TF_PLUGIN_CACHE_DIR:=${XDG_CACHE_HOME:-$HOME/.cache}/curdle/tofu-plugins}"
export TF_PLUGIN_CACHE_DIR
mkdir -p "$TF_PLUGIN_CACHE_DIR"

status=0
for dir in examples/multi-env/apps/*/ examples/multi-env/stacks/*/; do
  case "$dir" in
  # The stack calls acme/ci-runners/google, a made-up registry module that
  # shows a remote app source with a version, so it cannot be installed.
  */stacks/tools_ci-runners/)
    echo "Skipping $dir, whose app is a made-up registry module."
    continue
    ;;
  # The glob finds stacks only while the example's dir setting is flat. With
  # nested folders it would find env folders, which validate without error
  # since they are empty, so the stacks would never be checked.
  */stacks/*/)
    if [ ! -e "${dir}config.tf.json" ]; then
      echo "$dir is not a generated stack folder, since it has no config.tf.json."
      status=1
      continue
    fi
    ;;
  esac

  data="$(mktemp -d)"
  # init writes a lock file into the folder; one it creates is removed again,
  # since the example commits no lock files.
  had_lock=false
  [ -e "$dir.terraform.lock.hcl" ] && had_lock=true
  if ! TF_DATA_DIR="$data" tofu -chdir="$dir" init -backend=false -input=false -no-color >"$data/init.log" 2>&1; then
    echo "Failed to initialize $dir:"
    cat "$data/init.log"
    status=1
  elif ! TF_DATA_DIR="$data" tofu -chdir="$dir" validate -no-color >"$data/validate.log" 2>&1; then
    echo "$dir is not valid:"
    cat "$data/validate.log"
    status=1
  fi
  rm -rf "$data"
  "$had_lock" || rm -f "$dir.terraform.lock.hcl"
done

exit "$status"
