# A realistic multi-env setup: shared infrastructure in global and tools,
# backups in their own env, three deployment envs and a local env for
# developer machines.

opentofu {
  version = "~> 1.12"
}

# Every stack receives the tenants, so they are read once here.
data "json" "tenants" {
  path = "data/tenants.json"
}

locals {
  state_bucket = "acme-tofu-state"

  tenants = {
    for t in data.json.tenants.tenants : t.id => {
      name    = t.name
      domains = t.domains
      plan    = t.plan
    }
  }
}

defaults {
  dir = "${env.id}_${stack.name}"

  backend "gcs" {
    bucket = local.state_bucket
    prefix = "${env.id}_${stack.name}"
  }

  labels {
    managed-by = "opencurdle"
    env        = env.id
    stack      = stack.name
  }

  variables {
    env     = env.id
    project = params.cloud_project
    region  = params.region
  }

  variable "tenants" {
    description = "Every tenant, keyed by ID."
    value       = local.tenants
    type = map(object({
      name    = string
      domains = list(string)
      plan    = string
    }))
  }
}
