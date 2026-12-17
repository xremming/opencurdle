// Package config loads and evaluates OpenCurdle configurations.
//
// A configuration is a directory of .hcl files containing these top-level
// blocks and arguments. docs/src/content/docs/reference/configuration.md
// describes each of them in full.
//
//   - stacks_dir: the folder that stack folders are generated into.
//   - opentofu or terraform: the tool that runs the stacks, with its version
//     constraint, plugin_cache_dir and lock_platforms.
//   - data "json" "<name>": a local JSON file, available as data.json.<name>.
//   - locals: values derived from data and other locals.
//   - defaults: the lowest layer of every stack instance.
//   - env "<id>": a deployment target with an optional name, description and
//     after list. The rest of its body is a layer.
//   - required_provider "<name>": a provider's local name, source and
//     version, which stacks list in required_providers.
//   - provider "<name>": a configuration of a provider, evaluated per stack
//     instance, with an optional alias.
//   - secret_source "<name>": a command that reads secrets when OpenTofu runs.
//   - secret "<name>": a secret's source and key, evaluated per stack instance.
//   - stack "<name>": the envs the stack is deployed to and override "<env>"
//     blocks. The rest of its body is a layer.
//
// Every stack is expanded into one instance per env, identified as
// "<env>/<name>". The layers of an instance are merged in this order, later
// layers winning: defaults, the env, the stack, and the stack's override for
// the env. Attributes replace each other entirely; blocks with the same type
// and labels merge recursively, except that a backend block with a different
// type replaces the lower one. Inside backend configuration, a block that a
// layer repeats (such as a list of rules) replaces the lower layer's blocks
// of that type instead of merging with them.
//
// An app block takes a source, a version and an outputs block. Its other
// attributes are the arguments of the app module, as in an OpenTofu module
// block, so a higher layer can replace a single argument.
//
// Expressions can reference these names, depending on where they appear.
// docs/src/content/docs/reference/expressions.md lists exactly where.
//
//   - local, data: everywhere except in data sources and the opentofu and
//     terraform blocks.
//   - envs.<id>: any env, with its stacks once stacks are declared.
//   - env: the instance's env.
//   - stack: the instance itself, including its labels outside of params and
//     labels.
//   - stacks.<name>: another stack instance in the same env. Instances in other
//     envs are reached through envs.<id>.stacks.<name>.
//   - needs.<stack>.<output>: an output of an instance in the needs list,
//     only in app arguments and provider configurations. The needs name is
//     built from the list, keyed by each instance's stack name and by its ID,
//     as in needs["global/dns"].<output>; a stack name that two needed
//     instances share is only available through their IDs. Outputs are read
//     from the other instance's state when OpenTofu runs; expressions see a
//     placeholder string marked with OutputRef.
//   - params: the instance's merged params, outside of params themselves.
//   - provider.<name> and provider.<name>.<alias>: provider configurations,
//     for the providers list.
//   - required_provider.<name>: a required provider, for the
//     required_providers list.
//   - secret.<name>: a secret, only in provider configurations and environment
//     blocks.
//     Secret values are not known at generation time; expressions see a
//     placeholder string marked with SecretRef instead.
//   - secret_source.<name>: a secret source, only in secret blocks.
package config
