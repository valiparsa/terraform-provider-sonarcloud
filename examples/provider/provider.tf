terraform {
  required_providers {
    sonarcloud = {
      source  = "valiparsa/sonarcloud"
      version = "~> 0.1"
    }
  }
}

# Configure via environment variables SONARCLOUD_TOKEN and
# SONARCLOUD_ORGANIZATION (and optionally SONARCLOUD_URL). Never commit a real
# token to source control — prefer environment variables or a secret manager.
provider "sonarcloud" {
  # url          = "https://sonarcloud.io"
  # token        = "squ_xxxxxxxxxxxxxxxxxxxx"  # use SONARCLOUD_TOKEN instead
  # organization = "my-org"
}
