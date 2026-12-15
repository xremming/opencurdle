provider "google" {
  source  = "hashicorp/google"
  version = "~> 7.22"

  config {
    project        = params.cloud_project
    region         = params.region
    default_labels = stack.labels

    batching {
      send_after = "10s"
    }
  }
}

provider "cloudflare" {
  source  = "cloudflare/cloudflare"
  version = "~> 5.8"

  environment = {
    CLOUDFLARE_API_TOKEN = secret.cloudflare_token
  }
}

provider "keycloak" {
  source  = "keycloak/keycloak"
  version = "~> 5.10"

  config {
    url       = "https://auth.${params.domain}"
    realm     = "master"
    client_id = "admin-cli"
    username  = "opencurdle"
    password  = secret.identity_admin_password
  }
}

provider "github" {
  source  = "integrations/github"
  version = "~> 6.6"

  config {
    owner = "acme"
  }

  environment = {
    GITHUB_TOKEN = secret.github_token
  }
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
