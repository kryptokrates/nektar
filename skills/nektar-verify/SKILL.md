---
name: nektar-verify
description: >
  Export secret-scrubbed offline signed .zip proof bundles and .receipt.json receipts for pull requests
  and handoffs, verify them 100% offline in the local Nektar app or CLI, and adopt verified fixes safely.
---

# Nektar Proof Cards & Offline Verification

Use this skill when creating a verifiable handoff for a pull request, auditing an agent's work, or adopting a verified solution shared by another developer or subagent.

## Commands & MCP Tools

1. **Preview Shared vs. Private before sharing:**
   ```sh
   nektar share -preview
   ```
   Shows exactly which **Public** verified steps and files will be shared and confirms that **Locked Vault** (`> [!LOCK]`) blocks, **Working Memory** internals, and detected secrets stay private on your machine.
2. **Export a signed offline proof bundle (`.zip`):**
   ```sh
   nektar share -out fix.zip
   ```
   Produces a signed offline `.zip` archive (verified in the local Nektar app or `nektar verify`) with trajectory faithfulness proof (verifying tests passed *after* the final file edit).
3. **Verify offline (zero account, zero cloud):**
   ```sh
   nektar verify <verdict.receipt.json | lawbook.json | archive.zip>
   ```
   Or open it inside the local Nektar app or call the `verify` MCP tool (`verify(token="nektarr1....")`).
4. **Adopt a verified proof bundle into your own agents' memory:**
   ```sh
   nektar adopt <archive.zip | verdict.receipt.json>
   ```
   Verifies signatures, Merkle roots, and trajectory order offline before importing the solution into your local Space.
