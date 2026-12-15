# Manages the primary DNS zone and the records of every tenant domain.
# This is an example module: it only declares its interface.

variable "domain" {
  type        = string
  description = "The primary domain."
}

variable "tenant_domains" {
  type        = list(string)
  description = "The custom domains of all tenants."
}

output "zone_id" {
  value       = "zone-${replace(var.domain, ".", "-")}"
  description = "The ID of the primary DNS zone."
}
