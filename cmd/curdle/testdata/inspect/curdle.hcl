# Every kind of value that inspect converts, for TestInspect.

required_provider "aws" {
  source  = "hashicorp/aws"
  version = "~> 6.0"
}

secret_source "vault" {
  command = ["vault", "read"]
}

secret "token" {
  source = secret_source.vault
  key    = "TOKEN"
}

provider "aws" {
  region = "eu-west-1"
  token  = secret.token
  assume_role {
    role_arn = "arn:aws:iam::123:role/deploy"
  }
  default_tags {
    tags = { team = "platform" }
  }
  endpoints "sts" {
    url = "https://sts.example.com"
  }
}

provider "aws" {
  alias  = "us"
  region = "us-east-1"
}

env "dev" {
  description = "Development."
}

stack "database" {
  envs = [envs.dev]
  app {
    source = "./apps/database"
    outputs {
      url = "The database URL."
    }
  }
}

stack "api" {
  envs      = [envs.dev]
  needs     = [stacks.database]
  providers = [provider.aws, provider.aws.us]

  params {
    count    = 3
    ratio    = 0.25
    precise  = 0.1234567890123456789
    tiny     = 1.5e-400
    enabled  = true
    nothing  = null
    names    = ["a", "b"]
    unique   = toset(["x", "y"])
    tuple    = [1, "two", false]
    sizes    = tomap({ small = 1, large = 10 })
    nested   = { inner = { list = [1.5, 2], flag = false } }
    template = "$${literal} and %%{also}"
  }

  labels {
    team = "api"
  }

  environment {
    API_TOKEN = "Bearer ${secret.token}"
  }

  variable "replicas" {
    type        = number
    description = "How many replicas run."
    value       = 2
  }

  variable "password" {
    type      = string
    sensitive = true
    nullable  = false
    value     = "hunter2"
  }

  variable "settings" {
    type  = object({ name = string, port = optional(number, 8080) })
    value = { name = "api" }
  }

  backend "s3" {
    bucket = "state"
    key    = "dev/api.tfstate"
    assume_role {
      role_arn = "arn:aws:iam::123:role/state"
    }
  }

  app {
    source    = "./apps/api"
    providers = { aws = provider.aws, "aws.us" = provider.aws.us }
    db_url    = needs.database.url
    greeting  = "Connect to ${needs.database.url}"
    escaped   = "$${HOME} at ${needs.database.url}"
    outputs {
      endpoint = "The API endpoint."
    }
  }
}
