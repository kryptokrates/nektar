# OpenTofu IaC — One-Time GCS Remote State Bucket Bootstrap
#
# Creates a hardened, versioned Google Cloud Storage bucket to hold encrypted
# OpenTofu state for deploy/iac/{hetzner,gcp,dns}.
#
# Because this stack creates the state bucket itself, it intentionally uses local
# state and is run once per GCP project:
#
#   cd deploy/iac/bootstrap-state
#   tofu init
#   tofu apply -var="project_id=<your-gcp-project>"
#
# After apply, copy the printed `state_bucket` into backend.hcl (gitignored) or
# pass `-backend-config="bucket=<state_bucket>"` in deploy/iac/{hetzner,gcp,dns}.

terraform {
  required_version = ">= 1.8.0"
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "~> 6.12"
    }
  }
}

variable "project_id" {
  type        = string
  description = "Existing GCP project ID (same project hosting overlay2.nektar.run)"
}

variable "location" {
  type        = string
  default     = "EU"
  description = "GCS bucket location (EU multi-region or single region such as europe-west3)"
}

variable "bucket_name" {
  type        = string
  default     = ""
  description = "Globally unique GCS bucket name. Defaults to nektar-tofu-state-<project_id>."
}

variable "noncurrent_versions_to_keep" {
  type        = number
  default     = 30
  description = "Number of historical state versions to retain per stack before automatic pruning"
}

variable "noncurrent_retention_days" {
  type        = number
  default     = 90
  description = "Minimum age in days before pruned noncurrent state versions are deleted"
}

provider "google" {
  project = var.project_id
}

locals {
  resolved_bucket_name = var.bucket_name != "" ? var.bucket_name : "nektar-tofu-state-${var.project_id}"
}

resource "google_storage_bucket" "tofu_state" {
  name                        = local.resolved_bucket_name
  project                     = var.project_id
  location                    = var.location
  storage_class               = "STANDARD"
  force_destroy               = false
  uniform_bucket_level_access = true
  public_access_prevention    = "enforced"

  versioning {
    enabled = true
  }

  soft_delete_policy {
    retention_duration_seconds = 604800 # 7 days accidental-delete recovery window
  }

  lifecycle_rule {
    condition {
      num_newer_versions         = var.noncurrent_versions_to_keep
      days_since_noncurrent_time = var.noncurrent_retention_days
      with_state                 = "ARCHIVED"
    }
    action {
      type = "Delete"
    }
  }

  labels = {
    managed_by = "opentofu"
    service    = "nektar-iac-state"
  }

  lifecycle {
    prevent_destroy = true
  }
}

output "state_bucket" {
  value       = google_storage_bucket.tofu_state.name
  description = "GCS bucket name to pass via -backend-config=\"bucket=<value>\" in hetzner, gcp, and dns stacks"
}

output "init_commands" {
  value = {
    hetzner = "cd ../hetzner && tofu init -backend-config=\"bucket=${google_storage_bucket.tofu_state.name}\""
    gcp     = "cd ../gcp && tofu init -backend-config=\"bucket=${google_storage_bucket.tofu_state.name}\""
    dns     = "cd ../dns && tofu init -backend-config=\"bucket=${google_storage_bucket.tofu_state.name}\""
  }
  description = "Ready-to-run OpenTofu init commands for each stack"
}
