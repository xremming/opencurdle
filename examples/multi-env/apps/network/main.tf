# The VPC network of an env.
# This is an example module: it only declares its interface.

variable "cidr" {
  type        = string
  description = "The address range of the network."
}

variable "subnet_count" {
  type        = number
  description = "How many subnets to create."
}
