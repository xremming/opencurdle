# Configures a realm for every tenant on the identity server.
# This is an example module: it only declares its interface.

variable "realms" {
  type        = map(string)
  description = "Display names of the realms, keyed by tenant ID."
}
