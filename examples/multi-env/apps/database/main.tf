# The PostgreSQL database of an env.
# This is an example module: it only declares its interface.

variable "tier" {
  type        = string
  description = "The machine tier."
}

variable "replicas" {
  type        = number
  description = "How many read replicas to run."
}

variable "deletion_protection" {
  type        = bool
  description = "Whether the database is protected from deletion."
}
