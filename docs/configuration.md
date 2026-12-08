# Configuration reference

## Shim environment (`~/apps/commandcode2api/.env`)

| Variable | Default | Purpose |
|---|---|---|
| `COMMANDCODE_ACCOUNTS` | — | `name=key[,name=key…]`. One entry per subscription. **Required** unless `COMMANDCODE_API_KEY` is set. |
| `COMMANDCODE_API_KEY` | — | Legacy single key, becomes account `default`. |
| `PORT` | `18611` | Listen port. |
| `HOST` | `127.0.0.1` | Bind address. Keep on loopback; CPA talks to it locally. |
| `COMMANDCODE_BASE_URL` | `https://api.commandcode.ai` | Upstream base. |
| `COMMANDCODE_CLI_VERSION` | `0.52.1` | `x-command-code-version` fingerprint. Bump when the npm `command-code` version moves and requests start failing. |
| `SHIM_API_KEYS` | — | Comma-separated extra bearer tokens accepted with no account affinity. Empty means only account tokens authenticate. |
| `CMD_ZDR` | — | `1` sends `x-cmd-zdr: 1` (zero-data-retention routing). |

Account names must be unique. A duplicate name is ignored with a warning rather than silently shadowing.

## Shim endpoints

| Method | Path | Notes |
|---|---|---|
| `GET` | `/health` | Accounts, tokens, model count. |
| `GET` | `/v1/models` | OpenAI model list. |
| `GET` | `/v1/quota` | Quota for the calling account. `?all=1` returns every account plus `credits_total`. |
| `POST` | `/v1/chat/completions` | OpenAI chat completions, streaming and non-streaming. |

Auth is `Authorization: Bearer cc_<name>`. An unknown token is `401` — the shim never guesses an account.

## CPA `openai-compatibility` block

```yaml
openai-compatibility:
  - name: "commandcode"
    base-url: "http://127.0.0.1:18611/v1"
    prefix: "commandcode"
    api-key-entries:
      - api-key: "cc_main"
      - api-key: "cc_acc2"
    models:
      - name: "deepseek/deepseek-v4.1-flash"
        alias: "deepseek-v4.1-flash"
        max-context-length: 1000000
        input-modalities: [text]
      - name: "deepseek/deepseek-v4.1-flash-fast"
        alias: "deepseek-v4.1-flash-fast"
        max-context-length: 1000000
        input-modalities: [text]
      - name: "deepseek/deepseek-v4.1-flash-ultrafast"
        alias: "deepseek-v4.1-flash-ultrafast"
        max-context-length: 1048576
        input-modalities: [text]
      - name: "deepseek/deepseek-v4-pro"
        alias: "deepseek-v4-pro"
        max-context-length: 1000000
        input-modalities: [text]
      - name: "deepseek/deepseek-v4-flash"
        alias: "deepseek-v4-flash"
        max-context-length: 1000000
        input-modalities: [text]
      - name: "moonshotai/Kimi-K3"
        alias: "kimi-k3"
        max-context-length: 1000000
        input-modalities: [text, image]
      - name: "moonshotai/Kimi-K2.7-Code"
        alias: "kimi-k2.7-code"
        max-context-length: 256000
        input-modalities: [text, image]
      - name: "moonshotai/Kimi-K2.7-Code-Highspeed"
        alias: "kimi-k2.7-code-highspeed"
        max-context-length: 262000
        input-modalities: [text, image]
      - name: "moonshotai/Kimi-K2.6"
        alias: "kimi-k2.6"
        max-context-length: 256000
        input-modalities: [text, image]
      - name: "moonshotai/Kimi-K2.5"
        alias: "kimi-k2.5"
        max-context-length: 256000
        input-modalities: [text, image]
      - name: "zai-org/GLM-5.2"
        alias: "glm-5.2"
        max-context-length: 1000000
        input-modalities: [text]
      - name: "zai-org/GLM-5.2-Fast"
        alias: "glm-5.2-fast"
        max-context-length: 1000000
        input-modalities: [text]
      - name: "zai-org/GLM-5.1"
        alias: "glm-5.1"
        max-context-length: 200000
        input-modalities: [text]
      - name: "zai-org/GLM-5"
        alias: "glm-5"
        max-context-length: 200000
        input-modalities: [text]
      - name: "MiniMaxAI/MiniMax-M3"
        alias: "minimax-m3"
        max-context-length: 1000000
        input-modalities: [text, image]
      - name: "MiniMaxAI/MiniMax-M2.7"
        alias: "minimax-m2.7"
        max-context-length: 200000
        input-modalities: [text]
      - name: "MiniMaxAI/MiniMax-M2.5"
        alias: "minimax-m2.5"
        max-context-length: 200000
        input-modalities: [text]
      - name: "xiaomi/mimo-v2.5-pro"
        alias: "mimo-v2.5-pro"
        max-context-length: 1000000
        input-modalities: [text]
      - name: "xiaomi/mimo-v2.5"
        alias: "mimo-v2.5"
        max-context-length: 1000000
        input-modalities: [text]
      - name: "Qwen/Qwen3.7-Max"
        alias: "qwen3.7-max"
        max-context-length: 1000000
        input-modalities: [text]
      - name: "Qwen/Qwen3.7-Plus"
        alias: "qwen3.7-plus"
        max-context-length: 1000000
        input-modalities: [text, image]
      - name: "Qwen/Qwen3.6-Max-Preview"
        alias: "qwen3.6-max-preview"
        max-context-length: 200000
        input-modalities: [text]
      - name: "Qwen/Qwen3.6-Plus"
        alias: "qwen3.6-plus"
        max-context-length: 200000
        input-modalities: [text]
      - name: "stepfun/Step-3.7-Flash"
        alias: "step-3.7-flash"
        max-context-length: 256000
        input-modalities: [text, image]
      - name: "stepfun/Step-3.5-Flash"
        alias: "step-3.5-flash"
        max-context-length: 1000000
        input-modalities: [text]
      - name: "tencent/Hy3"
        alias: "hy3"
        max-context-length: 262144
        input-modalities: [text]
      - name: "nvidia/nemotron-3-ultra-550b-a55b"
        alias: "nemotron-3-ultra"
        max-context-length: 1000000
        input-modalities: [text]
      - name: "recursive/flint-v1.1:free"
        alias: "flint"
        max-context-length: 262144
        input-modalities: [text]
      - name: "reflection/beam-contributor:free"
        alias: "beam"
        max-context-length: 262144
        input-modalities: [text]
      - name: "stealth/glyph-cluster:free"
        alias: "glyph"
        max-context-length: 262144
        input-modalities: [text]
      - name: "thinkingmachines/inkling"
        alias: "inkling"
        max-context-length: 256000
        input-modalities: [text, image]
```

`prefix: "commandcode"` is CPA's native namespacing field; aliases stay bare and CPA exposes `commandcode/<alias>`. Keep the plugin's `prefix` (below) set to the same value so credentials are routed to the same namespace. Pair it with

```bash
curl -X PUT localhost:8317/v0/management/force-model-prefix \
  -H "Authorization: Bearer $CPA_MANAGEMENT_KEY" -H 'Content-Type: application/json' \
  -d '{"value":true}'
```

Without it, bare IDs from different providers collide and a request can silently resolve to another provider's model.

### Setting prefix via the API

```bash
curl -X PATCH localhost:8317/v0/management/openai-compatibility \
  -H "Authorization: Bearer $CPA_MANAGEMENT_KEY" -H 'Content-Type: application/json' \
  -d '{"name":"commandcode","value":{"prefix":"commandcode"}}'
```

Boolean management endpoints take `{"value": true}` — not `{"field-name": true}`.

## Credential file

`~/.config/cliproxyapi/auths/commandcode.json`

```json
{
  "type": "commandcode",
  "base_url": "http://127.0.0.1:18611/v1",
  "accounts": [
    { "name": "main", "api_key": "cc_main", "label": "Command Code (main)" }
  ]
}
```

A single-account file using `api_key` instead of `accounts` also works. `api_key` is the **shim token**, never the upstream `user_…` key — the shim holds that.

## Plugin

```yaml
plugins:
  enabled: true
  dir: "/home/YOU/apps/commandcode2api/plugin"
  configs:
    commandcode:
      enabled: true
      priority: 100
      # Optional; defaults to the plugin id `commandcode`. Keep in sync with
      # the `prefix` on the openai-compatibility channel. This is the namespace
      # clients use in model IDs, so two deployments can be told apart.
      prefix: "commandcode"
      # Optional overrides
      # base_url: "http://127.0.0.1:18611/v1"
      # cli_version: "0.52.1"
```

The plugin sets this prefix on every credential it parses, so CPA registers `prefix/model` and strips the prefix again before sending to the shim. Its quota provider also claims `openai-compatible-<prefix>`, so renaming the compat channel does not break the quota card.

`dir` must contain `commandcode.so` built from the separate [commandcode-cpa-plugin](https://github.com/tungmv/commandcode-cpa-plugin) repo. The plugin is built against the CPA v8 plugin ABI (`schema_version: 10`, ABI 1); re-run its `build.sh` after a major CPA upgrade.

## Verifying without the dashboard

```bash
# Which accounts does CPA know about?
curl -s localhost:8317/v8/management/credentials -H "Authorization: Bearer $MK" \
  | jq '.files[] | select(.provider=="commandcode") | {name,label,auth_index,supports_quota}'

# Quota for one credential
curl -s -X POST localhost:8317/v0/management/plugins/commandcode/quota \
  -H "Authorization: Bearer $MK" -H 'Content-Type: application/json' \
  -d '{"auth_index":"<index>"}' | jq
```
