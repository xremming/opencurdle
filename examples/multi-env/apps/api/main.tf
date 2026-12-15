# The API service of an env.
# This is an example module: it only declares its interface.

terraform {
  required_providers {
    google = {
      source = "hashicorp/google"

      # DNS records are published in the shared project's zone.
      configuration_aliases = [google.shared]
    }
  }
}

variable "dns_zone_id" {
  type        = string
  description = "The ID of the DNS zone the hostname is published in."
}

variable "hostname" {
  type        = string
  description = "The public hostname of the API."
}

variable "min_instances" {
  type        = number
  description = "The minimum number of instances to keep running."
}

variable "tenant_ids" {
  type        = list(string)
  description = "The IDs of the tenants the API serves."
}

output "url" {
  value       = "https://${var.hostname}"
  description = "The public URL of the API."
}
