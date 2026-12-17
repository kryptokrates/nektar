# OpenTofu IaC — Hetzner Cloud DNS Zone for `nektar.run`
#
# Single source of truth for every hostname served by Caddyfile.hetzner and Caddyfile.gcp:
#   Hetzner EU Primary: nektar.run, www.nektar.run, verify.nektar.run, overlay.nektar.run, testnet.nektar.run
#   GCP Replica:        overlay2.nektar.run, testnet2.nektar.run
#
# Uses the native `hcloud_zone` and `hcloud_zone_rrset` resources built into the official
# `hetznercloud/hcloud` provider (>= 1.54.0) — same HCLOUD_TOKEN as deploy/iac/hetzner, zero new vendor.
#
# Usage (direct IPs — works immediately even before hetzner/gcp states are migrated to GCS):
#   cd deploy/iac/dns
#   export HCLOUD_TOKEN="<hetzner-api-token>"
#   export TF_VAR_state_passphrase="<min-16-char-passphrase>"
#   tofu init -backend-config=backend.hcl
#   tofu apply \
#     -var="overlay1_ipv4=167.233.174.91" \
#     -var="overlay2_ipv4=34.44.182.202"
#
# Usage (linked automatically to hetzner + gcp GCS remote states):
#   tofu apply -var="use_remote_state=true" -var="state_bucket=<your-gcs-state-bucket>"

terraform {
  required_version = ">= 1.8.0"

  required_providers {
    hcloud = {
      source  = "hetznercloud/hcloud"
      version = "~> 1.54"
    }
  }

  backend "gcs" {
    prefix = "nektar/dns"
  }

  encryption {
    key_provider "pbkdf2" "state" {
      passphrase = var.state_passphrase
    }

    method "aes_gcm" "state" {
      keys = key_provider.pbkdf2.state
    }

    state {
      method   = method.aes_gcm.state
      enforced = true
    }

    plan {
      method   = method.aes_gcm.state
      enforced = true
    }

    remote_state_data_sources {
      default {
        method = method.aes_gcm.state
      }
    }
  }
}

variable "hcloud_token" {
  type        = string
  sensitive   = true
  default     = null
  description = "Hetzner Cloud API token (or set HCLOUD_TOKEN env var)"
}

variable "state_passphrase" {
  type        = string
  sensitive   = true
  description = "OpenTofu AES-GCM state encryption passphrase (>= 16 chars; pass via TF_VAR_state_passphrase)"

  validation {
    condition     = length(var.state_passphrase) >= 16
    error_message = "state_passphrase must be at least 16 characters long."
  }
}

variable "zone_name" {
  type        = string
  default     = "nektar.run"
  description = "Primary DNS zone managed in Hetzner Cloud DNS"
}

variable "default_ttl" {
  type        = number
  default     = 300
  description = "Default TTL in seconds for managed records (300s enables fast cutover and failover)"
}

variable "delete_protection" {
  type        = bool
  default     = true
  description = "Enable Hetzner API delete protection on the DNS zone"
}

variable "use_remote_state" {
  type        = bool
  default     = false
  description = "Read overlay1_ipv4 and overlay2_ipv4 automatically from GCS remote states (nektar/hetzner and nektar/gcp)"
}

variable "state_bucket" {
  type        = string
  default     = ""
  description = "GCS bucket name holding nektar/hetzner and nektar/gcp states (required when use_remote_state = true)"
}

variable "overlay1_ipv4" {
  type        = string
  default     = ""
  description = "Hetzner EU Primary IPv4 (explicit value or override over remote state)"
}

variable "overlay1_ipv6" {
  type        = string
  default     = ""
  description = "Optional Hetzner EU Primary IPv6 (used when enable_hetzner_ipv6 = true)"
}

variable "enable_hetzner_ipv6" {
  type        = bool
  default     = false
  description = "Publish AAAA records for Hetzner hostnames (requires overlay1_ipv6 or remote state output)"
}

variable "overlay2_ipv4" {
  type        = string
  default     = ""
  description = "GCP Replica IPv4 (explicit value or override over remote state)"
}

variable "caa_issuers" {
  type        = list(string)
  default     = ["letsencrypt.org", "sectigo.com"]
  description = "CA domains permitted in apex CAA records (defaults match Caddy ACME issuers: Let's Encrypt + ZeroSSL/Sectigo; set [] to omit)"
}

variable "extra_rrsets" {
  type = map(object({
    name = string
    type = string
    ttl  = optional(number)
    records = list(object({
      value   = string
      comment = optional(string)
    }))
  }))
  default     = {}
  description = "Optional additional RRsets (e.g. MX, TXT/SPF/DMARC for abuse@nektar.run)"
}

provider "hcloud" {
  token = var.hcloud_token
}

data "terraform_remote_state" "hetzner" {
  count   = var.use_remote_state ? 1 : 0
  backend = "gcs"
  config = {
    bucket = var.state_bucket
    prefix = "nektar/hetzner"
  }
}

data "terraform_remote_state" "gcp" {
  count   = var.use_remote_state ? 1 : 0
  backend = "gcs"
  config = {
    bucket = var.state_bucket
    prefix = "nektar/gcp"
  }
}

locals {
  hetzner_ipv4 = var.overlay1_ipv4 != "" ? var.overlay1_ipv4 : (
    var.use_remote_state ? try(data.terraform_remote_state.hetzner[0].outputs.overlay1_ipv4, "") : ""
  )

  hetzner_ipv6 = var.overlay1_ipv6 != "" ? var.overlay1_ipv6 : (
    var.use_remote_state ? try(data.terraform_remote_state.hetzner[0].outputs.overlay1_ipv6, "") : ""
  )

  gcp_ipv4 = var.overlay2_ipv4 != "" ? var.overlay2_ipv4 : (
    var.use_remote_state ? try(data.terraform_remote_state.gcp[0].outputs.overlay2_ipv4, "") : ""
  )

  # Must match every site block in deploy/iac/templates/Caddyfile.hetzner
  hetzner_a_hosts = {
    "@"       = "Hetzner EU Primary — nektar.run static site, WASM verifier & Agent API/MCP"
    "www"     = "Hetzner EU Primary — permanent redirect to https://nektar.run"
    "verify"  = "Hetzner EU Primary — permanent redirect to https://nektar.run/verify"
    "overlay" = "Hetzner EU Primary — Mainnet Bare-Origin LightBSV Overlay Hub"
    "testnet" = "Hetzner EU Primary — Testnet Overlay Hub & Starter-Fuel Faucet"
  }

  # Must match every site block in deploy/iac/templates/Caddyfile.gcp
  gcp_a_hosts = {
    "overlay2" = "GCP Replica — Mainnet Zero-Key Overlay Hub (BRC-88 GASP peer)"
    "testnet2" = "GCP Replica — Testnet Zero-Key Overlay Hub (BRC-88 GASP peer)"
  }
}

resource "hcloud_zone" "nektar_run" {
  name              = var.zone_name
  mode              = "primary"
  ttl               = var.default_ttl
  delete_protection = var.delete_protection

  labels = {
    managed_by = "opentofu"
    service    = "nektar-dns"
  }

  lifecycle {
    prevent_destroy = true
  }
}

resource "hcloud_zone_rrset" "hetzner_a" {
  for_each = local.hetzner_a_hosts

  zone = hcloud_zone.nektar_run.name
  name = each.key
  type = "A"
  ttl  = var.default_ttl

  records = [
    {
      value   = local.hetzner_ipv4
      comment = each.value
    }
  ]

  lifecycle {
    precondition {
      condition     = local.hetzner_ipv4 != ""
      error_message = "Set -var=\"overlay1_ipv4=<hetzner-ip>\" or enable use_remote_state with state_bucket."
    }
  }
}

resource "hcloud_zone_rrset" "hetzner_aaaa" {
  for_each = var.enable_hetzner_ipv6 ? local.hetzner_a_hosts : {}

  zone = hcloud_zone.nektar_run.name
  name = each.key
  type = "AAAA"
  ttl  = var.default_ttl

  records = [
    {
      value   = local.hetzner_ipv6
      comment = "${each.value} (IPv6)"
    }
  ]

  lifecycle {
    precondition {
      condition     = local.hetzner_ipv6 != ""
      error_message = "enable_hetzner_ipv6 is true, so set overlay1_ipv6 or expose overlay1_ipv6 from remote state."
    }
  }
}

resource "hcloud_zone_rrset" "gcp_a" {
  for_each = local.gcp_a_hosts

  zone = hcloud_zone.nektar_run.name
  name = each.key
  type = "A"
  ttl  = var.default_ttl

  records = [
    {
      value   = local.gcp_ipv4
      comment = each.value
    }
  ]

  lifecycle {
    precondition {
      condition     = local.gcp_ipv4 != ""
      error_message = "Set -var=\"overlay2_ipv4=<gcp-ip>\" or enable use_remote_state with state_bucket."
    }
  }
}

resource "hcloud_zone_rrset" "apex_caa" {
  count = length(var.caa_issuers) > 0 ? 1 : 0

  zone = hcloud_zone.nektar_run.name
  name = "@"
  type = "CAA"
  ttl  = 3600

  records = [
    for ca in var.caa_issuers : {
      value   = "0 issue \"${ca}\""
      comment = "Allow Caddy ACME certificate issuance via ${ca}"
    }
  ]
}

resource "hcloud_zone_rrset" "extra" {
  for_each = var.extra_rrsets

  zone    = hcloud_zone.nektar_run.name
  name    = each.value.name
  type    = each.value.type
  ttl     = coalesce(each.value.ttl, var.default_ttl)
  records = each.value.records
}

output "zone_name" {
  value       = hcloud_zone.nektar_run.name
  description = "Managed DNS zone name"
}

output "assigned_nameservers" {
  value       = hcloud_zone.nektar_run.authoritative_nameservers.assigned
  description = "Delegate nektar.run to these Hetzner authoritative nameservers at your registrar (GoDaddy)"
}

output "managed_a_records" {
  value = merge(
    {
      for host in keys(local.hetzner_a_hosts) :
      (host == "@" ? var.zone_name : "${host}.${var.zone_name}") => local.hetzner_ipv4
    },
    {
      for host in keys(local.gcp_a_hosts) :
      "${host}.${var.zone_name}" => local.gcp_ipv4
    }
  )
  description = "Every A record managed in sync with Caddyfile.hetzner and Caddyfile.gcp"
}
