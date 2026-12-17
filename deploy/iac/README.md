# Nektar Pure-IaC Hub & DNS Deployment (`deploy/iac/`)

Nektar has **one single, canonical server deployment path**: declarative **OpenTofu** + **Cloud-Init** + the static zero-CGO `nektar` binary running natively under hardened `systemd` behind Caddy TLS 1.3, with **Hetzner Cloud DNS** managed in code and **BSV Desktop (BRC-100) envelope-encrypted GCS remote state** (zero passphrases!).

**Zero Docker. Zero Compose files. Zero sidecars. Zero manual DNS drift.**

## Layout

```text
deploy/iac/
├── bootstrap-state/main.tf         # One-time hardened GCS bucket for encrypted OpenTofu remote state
├── hetzner/
│   ├── main.tf                     # Primary EU Spine (nektar.run + overlay.nektar.run + testnet.nektar.run)
│   └── backend.hcl.example         # Local backend config template (copy to gitignored backend.hcl)
├── gcp/
│   ├── main.tf                     # Zero-Key Replica (overlay2.nektar.run + testnet2.nektar.run)
│   └── backend.hcl.example
├── dns/
│   ├── main.tf                     # Hetzner Cloud DNS zone (`nektar.run`) covering every Caddy hostname
│   └── backend.hcl.example
├── scripts/
│   ├── bsv-desktop-key-provider.mjs      # OpenTofu external key provider using local BSV Desktop BRC-100 /encrypt & /decrypt
│   └── bsv-desktop-key-provider.test.mjs # Unit tests (round-trip rotation, wrong-identity fail-closed, loopback guard)
└── templates/
    ├── cloud-init.yaml.tftpl       # Shared zero-Docker VM bootstrap (sysctl, ufw, SSD mount, Caddy, systemd)
    ├── Caddyfile.hetzner           # Single source of truth for Hetzner TLS & /admin/* -> 403
    └── Caddyfile.gcp               # Single source of truth for GCP TLS & /admin/* -> 403
```

## 0. One-Time Remote State Bucket & BSV Desktop Encryption Setup

All three live stacks (`hetzner/`, `gcp/`, `dns/`) store their state in a shared GCS bucket in your existing GCP project (`nektar/hetzner`, `nektar/gcp`, `nektar/dns`) and enforce **OpenTofu native AES-256-GCM state & plan encryption** (`enforced = true`) backed by your local **BSV Desktop wallet (`http://127.0.0.1:3321`, BRC-100)**:

- **Zero passphrases & zero secret files on disk:** Every write generates a fresh random 32-byte Data Encryption Key (DEK) and wraps it via BSV Desktop `POST /encrypt` (`protocolID = [2, "nektar opentofu state"]`, `keyID = "v1"`, `counterparty = "self"`). Every read unwraps it via `POST /decrypt` and verifies your wallet identity key matches.
- **Portable across machines:** Restore your BSV Desktop seed on any workstation and OpenTofu can immediately decrypt and operate every stack.

Create the state bucket once:

```bash
cd deploy/iac/bootstrap-state
tofu init
tofu apply -var="project_id=<your-gcp-project>"
```

Then copy `backend.hcl.example` -> `backend.hcl` (gitignored) in `hetzner/`, `gcp/`, and `dns/` with the printed `state_bucket`, and make sure **BSV Desktop is open & unlocked** on `127.0.0.1:3321`.

### Migrating an existing unencrypted local `.tfstate` to BSV-Desktop-encrypted GCS

If `hetzner/` or `gcp/` already has an unencrypted local `terraform.tfstate`, temporarily supply an `unencrypted` fallback during the one-time migration so OpenTofu can read the plaintext state and re-encrypt it with BSV Desktop before uploading to GCS:

```bash
TF_ENCRYPTION='
  key_provider "external" "bsv_desktop" { command = ["node", "../scripts/bsv-desktop-key-provider.mjs"] }
  method "aes_gcm" "state" { keys = key_provider.external.bsv_desktop }
  method "unencrypted" "migrate" {}
  state {
    method = method.aes_gcm.state
    fallback { method = method.unencrypted.migrate }
  }
' tofu init -migrate-state -backend-config=backend.hcl
```

After `tofu init -migrate-state` succeeds, unset `TF_ENCRYPTION` — the committed `enforced = true` config refuses unencrypted state from that point on.

## 1. Provision Hetzner Primary (EU)

```bash
cd deploy/iac/hetzner
export HCLOUD_TOKEN="<hetzner-api-token>"
tofu init -backend-config=backend.hcl
tofu apply -var="ssh_public_key=$(cat ~/.ssh/id_ed25519.pub)"
```

Then create the box-local `0600` secrets file to arm Mainnet:

```bash
ssh root@<overlay1_ipv4> 'install -m 0600 /dev/null /etc/nektar/mainnet.env'
# Populate /etc/nektar/mainnet.env with:
#   NEKTAR_HTTP_TOKEN=<32-byte-hex>
#   NEKTAR_OPERATOR_TOKEN=<32-byte-hex>
#   OVERLAY_METRICS_TOKEN=<32-byte-hex>
ssh root@<overlay1_ipv4> 'systemctl start nektar-mainnet && nektar doctor --mainnet --hub --data-dir /var/lib/nektar/mainnet'
```

## 2. Provision GCP Zero-Key Replica (US / EU)

```bash
cd deploy/iac/gcp
tofu init -backend-config=backend.hcl
tofu apply \
  -var="project_id=<your-gcp-project>" \
  -var="ssh_public_key=$(cat ~/.ssh/id_ed25519.pub)"
```

Create `/etc/nektar/overlay2.env` (`0600`, owned by `root:root`) with `OVERLAY_METRICS_TOKEN=<32-byte-hex>`, then start the replica:

```bash
ssh nektarops@<overlay2_ipv4> 'sudo systemctl start nektar-overlay2'
```

## 3. Provision Hetzner Cloud DNS (`deploy/iac/dns/`)

`deploy/iac/dns/main.tf` uses the native `hcloud_zone` and `hcloud_zone_rrset` resources built into `hetznercloud/hcloud` (>= 1.54.0) — the same `HCLOUD_TOKEN` as Hetzner compute, zero extra DNS vendor — and keeps every hostname in `Caddyfile.hetzner` and `Caddyfile.gcp` (`nektar.run`, `www`, `verify`, `overlay`, `overlay2`, `testnet`, `testnet2`) strictly in sync (enforced by CI).

### Option A — Explicit IPs (works immediately for existing VMs)

```bash
cd deploy/iac/dns
export HCLOUD_TOKEN="<hetzner-api-token>"
tofu init -backend-config=backend.hcl
tofu apply \
  -var="overlay1_ipv4=167.233.174.91" \
  -var="overlay2_ipv4=34.44.182.202"
```

### Option B — Automatic Remote State Linking (recommended once `hetzner` & `gcp` states live in GCS)

```bash
tofu apply \
  -var="use_remote_state=true" \
  -var="state_bucket=<your-gcs-state-bucket>"
```

### Zero-Downtime Registrar Cutover (GoDaddy -> Hetzner Cloud DNS)

1. Run `tofu apply` in `deploy/iac/dns/` **first** (this creates the live Hetzner zone and every `A` + `CAA` record before any traffic switches).
2. Read the assigned Hetzner nameservers:
   ```bash
   tofu output assigned_nameservers
   ```
3. Verify Hetzner answers every hostname directly against one of those nameservers before changing registrar NS:
   ```bash
   for h in nektar.run www.nektar.run verify.nektar.run overlay.nektar.run overlay2.nektar.run testnet.nektar.run testnet2.nektar.run; do
     dig +short @"$(tofu output -json assigned_nameservers | jq -r '.[0]')" "$h" A
   done
   ```
4. Replace the GoDaddy nameservers (`ns57/ns58.domaincontrol.com`) for `nektar.run` with the exact `assigned_nameservers` list. Caddy will automatically obtain TLS certificates for `verify.nektar.run` on the first HTTPS hit once propagation completes.

## 4. Continuous Rollouts & Instant Rollback

Every successful `release` workflow automatically runs [deploy.yml](../../.github/workflows/deploy.yml):
1. Downloads the CI-built reproducible `nektar-linux-amd64.tar.gz` binary and verifies its SHA-256 on the host.
2. Saves `/usr/local/bin/nektar` -> `/usr/local/bin/nektar.prev` and atomically swaps in the new binary.
3. Validates and reloads `/etc/caddy/Caddyfile` from `deploy/iac/templates/Caddyfile.{hetzner,gcp}` (with automatic `.bak` restore on syntax error).
4. Restarts `systemd` units and checks `/readyz` + `/manifest.json` — rolling back automatically to `/usr/local/bin/nektar.prev` if any check fails.

## 5. Local Metrics & Observability Access (`/metrics`)

`/admin/*` is unconditionally blocked (`403`) at Caddy. `/metrics` is protected by **two layers**:

1. **Caddy edge guard (`metrics_guard`):** Rejects any request without `Authorization: Bearer <token>` with `403` at the edge (and optionally enforces `var.metrics_allowed_cidrs` via `not remote_ip ...`).
2. **Nektar constant-time Bearer auth:** Because Caddy sets `X-Forwarded-For`, `core.IsStrictDirectLoopback` returns `false` on proxied traffic and Nektar verifies `OVERLAY_METRICS_TOKEN` (hubs) or `NEKTAR_HTTP_TOKEN` / `NEKTAR_OPERATOR_TOKEN` (`nektar.run`) in constant time (fail-closed `403` when unset).

### Option A — Direct HTTPS from your local machine (Bearer token)

```bash
# Hetzner EU Primary Hub (`overlay.nektar.run`)
curl -fsS -H "Authorization: Bearer $OVERLAY_METRICS_TOKEN" https://overlay.nektar.run/metrics

# GCP Replica Hub (`overlay2.nektar.run`)
curl -fsS -H "Authorization: Bearer $OVERLAY2_METRICS_TOKEN" https://overlay2.nektar.run/metrics

# Hetzner Agent Spine (`nektar.run`)
curl -fsS -H "Authorization: Bearer $NEKTAR_HTTP_TOKEN" https://nektar.run/metrics
```

To additionally restrict HTTPS `/metrics` to your workstation/VPN IP(s) in OpenTofu:

```bash
tofu apply \
  -var="ssh_public_key=$(cat ~/.ssh/id_ed25519.pub)" \
  -var='metrics_allowed_cidrs=["<your-ip>/32"]'
```

*(For GitHub Actions `deploy.yml` rollouts, you can also set the repository variable `METRICS_ALLOWED_CIDRS` to a space-separated CIDR list so Caddy reloads preserve the same IP allowlist.)*

### Option B — Zero-token SSH loopback tunnel

```bash
# Hetzner primary (:18432 hub + :18430 spine)
ssh -N -L 18432:127.0.0.1:18432 -L 18430:127.0.0.1:18430 root@<overlay1_ipv4>
curl -fsS http://127.0.0.1:18432/metrics

# GCP replica (:18433 -> remote :18432)
ssh -N -L 18433:127.0.0.1:18432 nektarops@<overlay2_ipv4>
curl -fsS http://127.0.0.1:18433/metrics
```

Run `tofu output` in `deploy/iac/hetzner`, `deploy/iac/gcp`, or `deploy/iac/dns` to print the exact endpoints, nameservers, `curl` commands, and SSH tunnel lines for each stack.

## Why Zero-Docker + Pure IaC?

- **Detached SSD persistence:** Both `hcloud_volume` (`delete_protection = true`) and `google_compute_disk` (`prevent_destroy = true`) mount at `/var/lib/nektar`, so rebuilding or resizing a VM never touches SQLite WAL, keys, backups, or `bstore` blobs.
- **No firewall bypasses:** No Docker daemon mutating `iptables` behind `ufw` — only ports `80/443` (and restricted `22`) are open at both the cloud hypervisor firewall and host `ufw`.
- **Kernel-level isolation:** Every unit runs as unprivileged `nektar:nektar` with `ProtectSystem=strict`, `ProtectHome=true`, `PrivateTmp=true`, `NoNewPrivileges=true`, and `MemoryMax`.
- **Zero-scope GCP VM:** `service_account { scopes = [] }` guarantees zero cloud credentials on `169.254.169.254`.
- **Zero-trust remote state:** State files live in a versioned, uniform-access GCS bucket and are AES-GCM encrypted client-side before upload.
