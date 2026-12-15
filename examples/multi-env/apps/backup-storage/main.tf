# Stores backups in a separate project.
# This is an example module: it only declares its interface.

variable "location" {
  type        = string
  description = "Where the backup buckets live."
}
