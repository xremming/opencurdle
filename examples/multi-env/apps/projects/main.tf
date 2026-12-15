# Creates the cloud projects every env runs in.
# This is an example module: it only declares its interface.

variable "projects" {
  type        = list(string)
  description = "The IDs of the projects to create."
}
