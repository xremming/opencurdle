required_provider "google" {
  source  = "hashicorp/google"
  version = "~> 7.22"
}

provider "google" {
  project        = params.cloud_project
  region         = params.region
  default_labels = stack.labels

  batching {
    send_after = "10s"
  }
}

# The DNS zones live in the shared project, so stacks that publish records
# need a second configuration of the google provider.
provider "google" {
  alias = "shared"

  project        = "acme-shared"
  region         = "europe-west1"
  default_labels = stack.labels
}

required_provider "cloudflare" {
  source  = "cloudflare/cloudflare"
  version = "~> 5.8"
}

provider "cloudflare" {}

required_provider "keycloak" {
  source  = "keycloak/keycloak"
  version = "~> 5.10"
}

provider "keycloak" {
  url       = "https://auth.${params.domain}"
  realm     = "master"
  client_id = "admin-cli"
  username  = "opencurdle"
  password  = secret.identity_admin_password
}

required_provider "github" {
  source  = "integrations/github"
  version = "~> 6.6"
}

# The previous major version, for stacks that have not been migrated yet. It
# keeps the local name github, so the same provider configuration serves both.
required_provider "github_v5" {
  name    = "github"
  source  = "integrations/github"
  version = "~> 5.45"
}

provider "github" {
  owner = "acme"
}

secret_source "pass" {
  command = ["pass", "show", "acme/$KEY"]
}

secret "cloudflare_token" {
  source = secret_source.pass
  key    = "cloudflare/api-token"
}

# Every env has its own identity server and therefore its own admin password.
secret "identity_admin_password" {
  source = secret_source.pass
  key    = "identity/${env.id}/admin-password"
}

secret "github_token" {
  source = secret_source.pass
  key    = "github/token"
}
