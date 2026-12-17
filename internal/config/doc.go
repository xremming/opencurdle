// Package config loads and evaluates OpenCurdle configurations.
//
// A configuration is a folder of .hcl files. The configuration language, its
// blocks and the names that expressions can use are documented for users in
// docs/src/content/docs/reference/configuration.md and expressions.md; this
// comment does not repeat them, so that it cannot fall out of date.
//
// A Loader parses the files and evaluates them into a Config, which holds
// every env and one Instance per stack and env, identified as "<env>/<name>".
// The layers of an instance are merged before any expression is evaluated
// (merge.go and instance.go), in this order, later layers winning: defaults,
// the env, the stack, and the stack's override for the env. Expressions are
// then evaluated in the context of the instance, so that each keeps the
// source range of the layer that wrote it.
//
// Every mistake in a configuration is reported here, as hcl.Diagnostics with
// a subject that points at what to fix; the packages that consume a Config
// only report I/O errors and broken invariants. The guarantees that a loaded
// Config gives them, such as that every secret or output placeholder is
// backed by a SecretRef or OutputRef mark, are listed in CONTRIBUTING.md.
// opaque.go rejects the expressions that would act on a placeholder,
// check.go checks every evaluated value against its marks, and consumers
// read placeholders only through Template (placeholders.go).
package config
