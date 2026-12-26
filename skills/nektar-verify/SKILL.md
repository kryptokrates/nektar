---
name: nektar-verify
description: >
  Export secret-scrubbed offline signed MemoryPacket Delegated Graph Instances and .receipt.json Reconstructive Certificates for pull requests
  and handoffs, verify them 100% offline in the local Nektar app or CLI, and adopt verified fixes safely.
---

# Nektar Reconstructive Certificates & Offline Verification

Use this skill when creating a verifiable handoff for a pull request, auditing an agent's work, or adopting a verified solution shared by another developer or subagent.

## Commands & MCP Tools

1. **Preview Shared vs. Private before sharing:**
   ```sh
   nektar share -preview
   ```
   Shows exactly which **Public** verified fragments and files will be shared and confirms that **Vault** (`> [!LOCK]`) secrets and private **Context** fragments stay on your machine.
2. **Export a signed Delegated Graph Instance (`MemoryPacket` JSON):**
   ```sh
   nektar share -out fix.packet.json
   ```
   Produces a signed offline `nektar-memory-packet` Delegated Graph Instance (verified in the local Nektar app or `nektar verify`) with Execution Trace faithfulness proof (verifying tests passed *after* the final file edit).
3. **Verify offline (zero account, zero cloud):**
   ```sh
   nektar verify <verdict.receipt.json | lawbook.json | fix.packet.json>
   ```
   Or open it inside the local Nektar app or call the `verify` MCP tool (`verify(token="nektarr1....")`).
4. **Adopt a verified Delegated Graph Instance into your own agents' memory:**
   ```sh
   nektar adopt <fix.packet.json | verdict.receipt.json>
   ```
   Verifies Originator Signatures, Merkle roots, and Execution Trace order offline before importing the solution into your local Space.
