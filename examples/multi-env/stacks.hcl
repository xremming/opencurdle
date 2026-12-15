# Shared infrastructure.

# Every other stack runs in a project this stack creates, so it is applied
# whenever anything that depends on it is, even when no filter selects it.
stack "projects" {
  envs                    = [envs.global]
  providers               = [provider.google]
  include_with_dependents = true

  app {
    source = "./apps/projects"

    variables {
      projects = [
        "acme-shared",
        "acme-backups",
        "acme-dev",
        "acme-staging",
        "acme-prod",
      ]
    }
  }
}

stack "dns" {
  envs      = [envs.global]
  providers = [provider.google, provider.cloudflare]

  app {
    source = "./apps/dns"

    variables {
      domain         = vars.domain
      tenant_domains = sort(flatten([for t in local.tenants : t.domains]))
    }

    outputs {
      zone_id = "The ID of the primary DNS zone."
    }
  }
}

# Tooling.

stack "ci-runners" {
  envs      = [envs.tools]
  providers = [provider.google, provider.github]

  # The GitHub API rate limits concurrent writes.
  parallelism = false

  labels {
    team = "developer-experience"
  }

  app {
    source  = "acme/ci-runners/google"
    version = "2.1.0"

    variables {
      runner_count = 4
      machine_type = "e2-standard-4"
    }
  }
}

stack "monitoring" {
  envs      = [envs.tools]
  providers = [provider.google]

  app {
    source = "./apps/monitoring"

    variables {
      # The module fills in the placeholders itself, so they must reach it as
      # written: "$${" keeps opencurdle and OpenTofu from interpolating them.
      alert_template = "Alert in $${env}: $${summary}"
      watched_envs   = ["dev", "staging", "prod"]
    }
  }
}

stack "backup-storage" {
  envs      = [envs.backups]
  providers = [provider.google]

  variable "retention_days" {
    type        = number
    description = "How long backups are kept."
    value       = 35
  }

  app {
    source = "./apps/backup-storage"

    variables {
      location = "EU"
    }
  }
}

# Deployment envs.

stack "network" {
  envs      = [envs.dev, envs.staging, envs.prod]
  providers = [provider.google]

  app {
    source = "./apps/network"

    variables {
      cidr         = vars.cidr
      subnet_count = 1
    }
  }

  override "prod" {
    app {
      variables {
        subnet_count = 3
      }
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

    variables {
      tier                = "db-custom-1-3840"
      replicas            = 0
      deletion_protection = env.id == "prod"
    }
  }

  override "prod" {
    # Failovers are not safe to run in parallel with other changes.
    parallelism = false

    app {
      variables {
        tier     = "db-custom-4-15360"
        replicas = 2
      }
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

    variables {
      hostname = "auth.${vars.domain}"
      replicas = 2
    }
  }

  # There is no database stack on developer machines; the identity server
  # runs with an embedded database there.
  override "local" {
    needs = []

    app {
      variables {
        replicas = 1
      }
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

    variables {
      realms = { for id, t in local.tenants : id => t.name }
    }
  }
}

stack "api" {
  envs      = [envs.local, envs.dev, envs.staging, envs.prod]
  needs     = [stacks.database, stacks.identity-config, envs.global.stacks.dns]
  providers = [provider.google]

  app {
    source = "./apps/api"

    variables {
      hostname      = "api.${vars.domain}"
      min_instances = 0
      tenant_ids    = sort(keys(local.tenants))
    }

    outputs {
      url = "The public URL of the API."
    }
  }

  override "local" {
    needs = [stacks.identity-config]
  }

  override "prod" {
    app {
      variables {
        min_instances = 2
      }
    }
  }
}
