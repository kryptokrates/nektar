# nektar for OpenClaw (MCP + Optional Native `plugins.slots.memory` Plugin)

Connect OpenClaw to Nektar for pre-turn Space recall (`before_prompt_build`), hash-chained `0x02` execution trace capture, post-turn `nektarr1.*` receipt verification (`agent_end`), and the 5-tool `"memory"` MCP surface.

## Zero-Config Setup

```bash
# 1. Start local nektar (follows BSV Desktop wallet or defaults to Mainnet :18420; pass --testnet for :18430)
nektar serve

# 2. Conflict-free auto-dock (wires mcp.servers.nektar + SKILL.md without clobbering existing memory slot plugins)
nektar dock openclaw

# Or opt into OpenClaw's exclusive plugins.slots.memory slot:
nektar dock openclaw --native-slot
```

## Example `~/.openclaw/openclaw.json` (`--native-slot`)

```json
{
  "plugins": {
    "slots": {
      "memory": "nektar-memory"
    },
    "allow": ["nektar-memory"],
    "entries": {
      "nektar-memory": {
        "enabled": true,
        "config": {
          "url": "http://127.0.0.1:18420",
          "autoRecall": true,
          "verifyReceipts": true
        },
        "hooks": {
          "allowPromptInjection": true,
          "allowConversationAccess": true
        }
      }
    }
  }
}
```

Verify with `nektar dock status`, `openclaw plugins list`, and `openclaw doctor`.
