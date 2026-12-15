opentofu {
  version = "~> 1.12"
}

data "json" "tenants" {
  path = "tenants.json"
}

locals {
  state_bucket = "acme-terraform-state"
  tenants = {
    for t in data.json.tenants.tenants : t.id => {
      name    = t.name
      domains = t.domains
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
    tf-env   = env.id
    tf-stack = "${env.id}_${stack.name}"
  }

  variables {
    env = env.id
  }

  # The tenants are declared with an explicit type, because the type inferred
  # from a for expression would be an object with one attribute per tenant.
  variable "tenants" {
    type        = map(object({ name = string, domains = list(string) }))
    description = "Every tenant, keyed by ID."
    value       = local.tenants
  }
}

env "global" {
  params {
    cloud_project = "acme-shared"
  }
}

# The tools env shares its cloud project with global: envs are deployment
# targets, not cloud accounts.
env "tools" {
  name = "Tools"

  params {
    cloud_project = "acme-shared"
  }
}

env "local" {
  description = "Developer machines."

  backend "local" {}

  params {
    cloud_project = "acme-dev"
    domain        = "localhost"
  }
}

env "dev" {
  name  = "Development"
  after = [envs.global]

  params {
    cloud_project = "acme-dev"
    domain        = "dev.example.com"
  }
}

env "staging" {
  after = [envs.dev]

  params {
    cloud_project = "acme-staging"
    domain        = "staging.example.com"
  }
}

env "prod" {
  name  = "Production"
  after = [envs.staging]

  params {
    cloud_project = "acme-prod"
    domain        = "example.com"
  }

  labels {
    criticality = "high"
  }
}

provider "google" {
  source  = "hashicorp/google"
  version = "~> 7.22"

  config {
    project        = params.cloud_project
    default_labels = merge(stack.labels, { "tf-provider" = "google" })

    batching {
      send_after = "10s"
    }
  }
}

provider "keycloak" {
  source  = "keycloak/keycloak"
  version = "~> 5.10"

  config {
    url       = "https://auth.${params.domain}"
    client_id = "admin-cli"
    password  = secret.keycloak_password
  }
}

provider "googleworkspace" {
  source  = "hashicorp/googleworkspace"
  version = "~> 0.7"

  environment = {
    GOOGLEWORKSPACE_CREDENTIALS = secret.workspace_key
  }
}

secret_source "vault" {
  command = ["vault-cli", "read", "$KEY"]
}

secret "keycloak_password" {
  source = secret_source.vault
  key    = "KEYCLOAK_PASSWORD_${upper(env.id)}"
}

secret "workspace_key" {
  source = secret_source.vault
  key    = "WORKSPACE_KEY"
}
