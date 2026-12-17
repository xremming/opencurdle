# Shared infrastructure.

# Every other stack runs in a project this stack creates, so it is applied
# whenever anything that depends on it is, even when no filter selects it.
stack "projects" {
  envs                    = [envs.global]
  providers               = [provider.google]
  include_with_dependents = true

  app {
    source = "./apps/projects"

    projects = [
      "acme-shared",
      "acme-backups",
      "acme-dev",
      "acme-staging",
      "acme-prod",
    ]
  }
}

# Env order runs the projects stack before the stacks of every other env, but
# within global, dns has to list it in needs.
stack "dns" {
  envs      = [envs.global]
  needs     = [stacks.projects]
  providers = [provider.google, provider.cloudflare]

  environment {
    CLOUDFLARE_API_TOKEN = secret.cloudflare_token
  }

  app {
    source = "./apps/dns"

    domain         = params.domain
    tenant_domains = sort(flatten([for t in local.tenants : t.domains]))

    outputs {
      zone_id = "The ID of the primary DNS zone."
    }
  }
}

# Tooling.

stack "ci-runners" {
  envs      = [envs.tools]
  providers = [provider.google, provider.github]

  # Still on the previous major version of the GitHub provider.
  required_providers = [required_provider.github_v5]

  environment {
    GITHUB_TOKEN = secret.github_token
  }

  # The GitHub API rate limits concurrent writes.
  parallelism = false

  labels {
    team = "developer-experience"
  }

  app {
    source  = "acme/ci-runners/google"
    version = "2.1.0"

    runner_count = 4
    machine_type = "e2-standard-4"
  }
}

stack "monitoring" {
  envs      = [envs.tools]
  providers = [provider.google]

  app {
    source = "./apps/monitoring"

    # The module fills in the placeholders itself, so they must reach it as
    # written: "$${" keeps OpenCurdle and OpenTofu from interpolating them.
    alert_template = "Alert in $${env}: $${summary}"
    watched_envs   = ["dev", "staging", "prod"]
  }
}

# A stack without an app: its resources are in a hand-written main.tf in its
# stack folder, next to the generated files, and read the root variables
# declared here.
stack "backup-storage" {
  envs      = [envs.backups]
  providers = [provider.google]

  variables {
    location = "EU"
  }

  variable "retention_days" {
    type        = number
    description = "How long backups are kept."
    value       = 35
  }

  # An explicit type, because the one inferred from the value would be an
  # object with an attribute per tenant.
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

# Deployment envs.

stack "network" {
  envs      = [envs.dev, envs.staging, envs.prod]
  providers = [provider.google]

  app {
    source = "./apps/network"

    cidr         = params.cidr
    subnet_count = 1
  }

  override "prod" {
    app {
      subnet_count = 3
    }
  }
}

stack "database" {
  envs      = [envs.dev, envs.staging, envs.prod]
  needs     = [stacks.network]
  providers = [provider.google]

  labels {
    team = "data"
  }

  app {
    source = "./apps/database"

    tier                = "db-custom-1-3840"
    replicas            = 0
    deletion_protection = env.id == "prod"
  }

  override "prod" {
    # Failovers are not safe to run in parallel with other changes.
    parallelism = false

    app {
      tier     = "db-custom-4-15360"
      replicas = 2
    }
  }
}

stack "identity" {
  envs      = [envs.local, envs.dev, envs.staging, envs.prod]
  needs     = [stacks.database]
  providers = [provider.google]

  labels {
    team = "identity"
  }

  app {
    source = "./apps/identity"

    hostname = "auth.${params.domain}"
    replicas = 2
  }

  # There is no database stack on developer machines; the identity server
  # runs with an embedded database there.
  override "local" {
    needs = []

    app {
      replicas = 1
    }
  }
}

stack "identity-config" {
  envs      = [envs.local, envs.dev, envs.staging, envs.prod]
  needs     = [stacks.identity]
  providers = [provider.keycloak]

  labels {
    team = "identity"
  }

  app {
    source = "./apps/identity-config"

    realms = { for id, t in local.tenants : id => t.name }
  }
}

stack "api" {
  envs      = [envs.local, envs.dev, envs.staging, envs.prod]
  needs     = [stacks.database, stacks.identity-config, envs.global.stacks.dns]
  providers = [provider.google, provider.google.shared]

  app {
    source = "./apps/api"

    # OpenTofu reads this from the state of global/dns when it runs. The
    # stack has to be in needs before its outputs can be used.
    dns_zone_id = needs.dns.zone_id

    hostname      = "api.${params.domain}"
    min_instances = 0
    tenant_ids    = sort(keys(local.tenants))

    outputs {
      url = "The public URL of the API."
    }
  }

  override "local" {
    needs = [stacks.identity-config, envs.global.stacks.dns]
  }

  override "prod" {
    app {
      min_instances = 2
    }
  }
}
