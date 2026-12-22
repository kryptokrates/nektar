---
name: nektar-verify
description: >
  Export secret-scrubbed offline .proof.html Proof Cards for pull requests and handoffs, verify receipts
  and archives 100% offline, and adopt verified fixes from teammates into your local agent memory.
---

# Nektar Proof Cards & Offline Verification

Use this skill when creating a verifiable handoff for a pull request, auditing an agent's work, or adopting a verified solution shared by another developer or subagent.

## Commands & MCP Tools

1. **Preview Shared vs. Private before sharing:**
   ```sh
   nektar share -preview
   ```
   Shows exactly which **Public** verified steps and files will be shared and confirms that **Locked Vault** (`> [!LOCK]`) blocks, **Working Memory** internals, and detected secrets stay private on your machine.
2. **Export a 1-click self-verifying Proof Card (`.proof.html`):**
   ```sh
   nektar share -open
   ```
   Produces a standalone offline HTML card embedding a signed `.zip` archive and trajectory faithfulness proof (verifying tests passed *after* the final file edit).
3. **Verify offline (zero account, zero cloud):**
   ```sh
   nektar verify <file.proof.html | verdict.receipt.json | archive.zip>
   ```
   Or call the `verify` MCP tool (`verify(token="nektarr1....")`).
4. **Adopt a verified Proof Card into your own agents' memory:**
   ```sh
   nektar adopt <file.proof.html>
   ```
   Verifies signatures, Merkle roots, and trajectory order offline before importing the solution into your local Space.
