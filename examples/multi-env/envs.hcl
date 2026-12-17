env "global" {
  description = "Infrastructure every other env builds on."

  params {
    cloud_project = "acme-shared"
    region        = "europe-west1"
    domain        = "example.com"
  }
}

# Envs are deployment targets, not cloud accounts: tools shares its cloud
# project with global.
env "tools" {
  name        = "Tools"
  description = "Internal tooling."
  after       = [envs.global]

  params {
    cloud_project = "acme-shared"
    region        = "europe-west1"
    domain        = "tools.example.com"
  }
}

# Backups keep their state in a separate bucket, so that losing the main state
# bucket cannot take the backups' state with it.
env "backups" {
  name  = "Backups"
  after = [envs.global]

  backend "gcs" {
    bucket = "acme-tofu-state-backups"
  }

  params {
    cloud_project = "acme-backups"
    region        = "europe-north1"
    domain        = "example.com"
  }
}

# Developer machines keep their state on disk, but still use a cloud project
# that the global env creates.
env "local" {
  name        = "Local"
  description = "Developer machines, with state on disk."
  after       = [envs.global]

  backend "local" {}

  params {
    cloud_project = "acme-dev"
    region        = "europe-west1"
    domain        = "localhost"
  }
}

env "dev" {
  name  = "Development"
  after = [envs.global]

  params {
    cloud_project = "acme-dev"
    region        = "europe-west1"
    domain        = "dev.example.com"
    cidr          = "10.10.0.0/16"
  }
}

env "staging" {
  name  = "Staging"
  after = [envs.dev]

  params {
    cloud_project = "acme-staging"
    region        = "europe-west1"
    domain        = "staging.example.com"
    cidr          = "10.20.0.0/16"
  }
}

env "prod" {
  name  = "Production"
  after = [envs.staging]

  params {
    cloud_project = "acme-prod"
    region        = "europe-west1"
    domain        = "example.com"
    cidr          = "10.30.0.0/16"
  }

  labels {
    criticality = "high"
  }
}
