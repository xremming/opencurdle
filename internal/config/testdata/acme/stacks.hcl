stack "projects" {
  envs                    = [envs.global]
  providers               = [provider.google]
  include_with_dependents = true
}

stack "dns" {
  envs      = [envs.global]
  providers = [provider.google]

  app {
    source = "./apps/dns"

    outputs {
      zone = "The DNS zone of the primary domain."
    }
  }
}

stack "network" {
  envs      = [envs.dev, envs.staging, envs.prod]
  providers = [provider.google]

  app {
    source = "./apps/network"

    cidr = "10.0.0.0/16"
  }
}

stack "database" {
  envs      = [envs.dev, envs.staging, envs.prod]
  needs     = [stacks.network]
  providers = [provider.google]

  app {
    source = "./apps/database"

    tier                = "small"
    replicas            = 1
    deletion_protection = env.id == "prod"
  }

  override "prod" {
    parallelism = false

    app {
      tier     = "large"
      replicas = 3
    }
  }
}

stack "auth-config" {
  envs      = [envs.local, envs.dev, envs.prod]
  needs     = [envs.global.stacks.dns]
  providers = [provider.google, provider.keycloak]

  params {
    realm = "acme-${env.id}"
  }

  app {
    source = "./apps/auth-config"

    realm = params.realm
  }

  override "prod" {
    params {
      realm = "acme"
    }
  }
}

stack "inboxes" {
  envs      = [envs.tools]
  providers = [provider.googleworkspace]

  environment {
    GOOGLEWORKSPACE_CREDENTIALS = secret.workspace_key
  }

  app {
    source  = "acme/inboxes/google"
    version = "1.2.0"
  }
}
