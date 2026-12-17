# Written by hand: the backup-storage stack has no app, so its resources are
# here, next to the files OpenCurdle generates, which leaves this file alone.
# The variables come from the stack's configuration in stacks.hcl.

# Each tenant's backups have a bucket of their own, so that they can be
# deleted together when the tenant leaves.
resource "google_storage_bucket" "backups" {
  for_each = var.tenants

  name     = "acme-backups-${each.key}"
  location = var.location

  retention_policy {
    retention_period = var.retention_days * 24 * 60 * 60
  }

  labels = {
    tenant = each.key
  }
}
