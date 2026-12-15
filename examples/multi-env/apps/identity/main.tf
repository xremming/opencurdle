# The identity server of an env.
# This is an example module: it only declares its interface.

variable "hostname" {
  type        = string
  description = "The public hostname of the identity server."
}

variable "replicas" {
  type        = number
  description = "How many instances to run."
}
