# Design: `agusage` — Unified Model Instance & Account Usage CLI

Date: 2026-12-14  
Project: `agent-wrapper` (`cmd/agusage`), `ai-info` (`provider-types.toml`)

## 1. Goal

Provide a single static Go CLI (`agusage`) in `agent-wrapper` that queries quota, rate-limit windows (`5h`, `7d`, `1m`, `1m_code`), balance, and reset/dead times across:
1. Instances configured in `~/.agent_instances.toml` (with `usage_enable = true`), using defaults from `ai-info/provider-types.toml` and flat instance-level overrides.
2. Antigravity accounts managed by `agp` (via `agp usage --json` or shared package).

Consumers:
- Human CLI usage (table view, `--json`, `--yaml`).
- `info_widget` (`LLMUsageWidget`), replacing its standalone Bun fetcher.
- `/opt/wk/foundation/taper/services/agent-task-runner`, unifying `agp` + `cld` + `cdx` quota/limit/deadline probing.

---

## 2. Configuration Schema

### 2.1 `ai-info/provider-types.toml`

Add an optional `[provider_types.<type>.usage]` table per provider type:

```toml
[provider_types.bigmodel.usage]
adapter = "bigmodel"
method  = "GET"
url     = "{base}/api/monitor/usage/quota/limit"
auth    = "raw" # raw | bearer | x-api-key

[provider_types.tm.usage]
adapter = "tm"
method  = "GET"
url     = "{base}/user/balance"
auth    = "bearer"
```

Template placeholders in `url`:
- `{base}`: instance `base_url` with trailing slashes stripped.

### 2.2 `~/.agent_instances.toml` (Flat Fields)

Instances opt in explicitly with `usage_enable = true` (default `false`, symmetric with `cld_enable` / `codex_enable`). Optional flat overrides:

```toml
[instances.bigmodelt]
type = "bigmodel"
base_url = "https://open.bigmodel.cn"
secret_key_name = "bigmodel"
usage_enable = true

# Optional flat overrides:
# usage_adapter   = "kimi"                  # bigmodel | kimi | claude_oauth | tm
# usage_method    = "GET"                   # HTTP method
# usage_url       = "https://..."           # full URL (or {base} template)
# usage_auth      = "bearer"                # raw | bearer | x-api-key
# usage_proxy     = "http://127.0.0.1:7890" # proxy URL for usage query
# usage_token_cmd = "..."                   # optional command for OAuth tokens (e.g. claude_oauth)
```

Resolution order per field: `instance.usage_*` > `provider_types.<type>.usage.*` > adapter default.

---

## 3. Unified Output Contract (`--json` / `--yaml` / Table)

Top-level JSON:
```json
{
  "fetched_at": "2026-12-14T14:50:00+08:00",
  "items": [
    {
      "source": "instance",
      "name": "bigmodelt",
      "type": "bigmodel",
      "tier": "pro",
      "is_valid": true,
      "windows": [
        {
          "window": "5h",
          "used_percent": 12.0,
          "remaining_percent": 88.0,
          "reset_at": "2026-12-14T17:00:00+08:00",
          "reset_in": "2h10m",
          "reset_in_seconds": 7800
        }
      ]
    },
    {
      "source": "instance",
      "name": "gzlangze",
      "type": "tm",
      "is_valid": true,
      "balance": {
        "remaining": 42.5,
        "unit": "USD"
      }
    }
  ]
}
```

- Single-item errors populate `"error": "..."` on that item without failing the overall command.
- `agp` accounts are included with `"source": "agp"`, `"type": "antigravity"`, mapping `5h` / `7d` (or bucket windows) into `windows[]` (controllable via `--no-agp` / `--source instance|agp|all`).

---

## 4. Initial Adapters

| Adapter | Default Method & URL | Auth / Headers | Extracted Fields |
|---|---|---|---|
| `bigmodel` | `GET {base}/api/monitor/usage/quota/limit` | `Authorization: <key>` (`raw`) | `tier`, `5h` & `7d` `used_percent`, `remaining_percent`, `reset_at` |
| `kimi` | `GET {base}/v1/usages` | `Authorization: Bearer <key>`, `User-Agent: KimiCLI/1.6` | `tier`, `5h`, `7d`, `1m_total`, `1m_code` |
| `claude_oauth` | `GET {base}/api/oauth/usage` | `Authorization: Bearer <token>`, `anthropic-beta: oauth-2025-04-20` (requires `usage_proxy`) | `5h`, `7d` |
| `tm` | `GET {base}/user/balance` | `Authorization: Bearer <key>`, `User-Agent: cc-switch/1.0` | `is_valid`, `balance.remaining`, `balance.unit = "USD"` |
| `agp` | `agp usage --json` (or shared `agp` usage probe) | Antigravity OAuth file tokens | `tier` (`plan`), `windows[]` (`remaining_percent`, `reset_at`, `reset_in_seconds`) |

---

## 5. Implementation Plan

1. **Extend `ai-info/provider-types.toml` & `internal/instances`**
   - Add `Usage` config structs to `ProviderTypes` (`[provider_types.<type>.usage]`) and flat `usage_*` fields to `RawInstance` / `Instance`.
   - Add `[provider_types.bigmodel.usage]` and `[provider_types.tm.usage]` to `ai-info/provider-types.toml` (and push `ai-info`).
2. **Implement `agent-wrapper/internal/usage/`**
   - Unified report types (`Report`, `Item`, `Window`, `Balance`), JSON/YAML/table renderers.
   - HTTP client with proxy support (`http://` & `socks5://`).
   - Adapters: `bigmodel`, `kimi`, `claude_oauth`, `tm`, and `agp` aggregator.
   - Unit tests for config resolution, every adapter parser, and JSON/table rendering.
3. **Implement `agent-wrapper/cmd/agusage/`**
   - CLI flags: `--json`, `--yaml`, `--no-agp`, `--source <all|instance|agp>`, `--instance <name>`, `--version`, `--help`.
   - Update `mise.toml`, `scripts/build.sh`, `scripts/release.sh` to include `agusage`.
4. **Verify**
   - `go vet ./...`, `go test ./...`, `mise run install-local`, and run `agusage --json` / `agusage` live.
