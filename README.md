# pi-cpa-provider

Use **CLIProxyAPI** (CPA) as a provider in [pi](https://github.com/badlogic/pi-mono), with **Command Code Go-plan** accounts wired in as a multi-account upstream.

This repo is the pi-side extension: a dependency-free Node shim that translates CommandCode's undocumented `/alpha/generate` JSONL wire into an OpenAI-compatible `/v1/chat/completions` endpoint. It handles reasoning, tool calls, streaming, usage, and N accounts.

The CPA quota/credential plugin lives in its own repo: [commandcode-cpa-plugin](https://github.com/tungmv/commandcode-cpa-plugin).

You point pi at CPA. CPA points at the shim. The shim points at CommandCode.

```
pi ──▶ CLIProxyAPI (:8317) ──▶ commandcode2api (:18611) ──▶ api.commandcode.ai
        │
        └── commandcode-cpa-plugin: quota + credentials per account
```

## Why the shim exists

The CommandCode **Go plan** ($1/mo) has no Provider API access. `POST /provider/v1/chat/completions` returns:

```json
{ "error": { "code": "upgrade_required",
  "message": "Your Go plan doesn't include API access…" } }
```

The only inference path the plan grants is `/alpha/generate` — the endpoint CommandCode's own CLI uses on every turn. It speaks a custom JSONL envelope, not OpenAI chat, so it needs a translator. That is the whole job of `shim/app.mjs`.

This is an unofficial integration. It depends on an undocumented endpoint and on the `x-command-code-version` fingerprint the CLI sends, so **it can break when CommandCode ships a CLI update**. See [Limitations](#limitations).

## Quick start

### 1. Shim

```bash
git clone https://github.com/tungmv/pi-cpa-provider
cd pi-cpa-provider
mkdir -p ~/apps/commandcode2api
cp shim/app.mjs ~/apps/commandcode2api/
cp .env.example ~/apps/commandcode2api/.env
chmod 600 ~/apps/commandcode2api/.env
$EDITOR ~/apps/commandcode2api/.env      # add COMMANDCODE_ACCOUNTS=main=user_xxx
```

Run it:

```bash
node ~/apps/commandcode2api/app.mjs        # or use commandcode2api.service
curl -s localhost:18611/health | jq
```

### 2. CLIProxyAPI

Register the shim as an `openai-compatibility` channel in `config.yaml`:

```yaml
openai-compatibility:
  - name: "commandcode"
    base-url: "http://127.0.0.1:18611/v1"
    # One entry per CommandCode account. Each key is that account's shim token
    # (cc_<name>), so routing spreads load and every account gets its own card.
    api-key-entries:
      - api-key: "cc_main"
      - api-key: "cc_acc2"
    models:
      - name: "deepseek/deepseek-v4.1-flash"
        alias: "deepseek-v4.1-flash"
        max-context-length: 1000000
        input-modalities: [text]
      # ... full roster in docs/configuration.md
```

Enable CPA's native prefix so model IDs are namespaced by provider:

```bash
curl -X PATCH localhost:8317/v0/management/openai-compatibility \
  -H "Authorization: Bearer $CPA_MANAGEMENT_KEY" -H 'Content-Type: application/json' \
  -d '{"name":"commandcode","value":{"prefix":"commandcode"}}'

# Recommended: force prefixes globally, otherwise bare IDs collide across
# providers and silently route to the wrong model.
curl -X PUT localhost:8317/v0/management/force-model-prefix \
  -H "Authorization: Bearer $CPA_MANAGEMENT_KEY" -H 'Content-Type: application/json' \
  -d '{"value":true}'
```

### 3. Quota / multi-account plugin (optional)

Install the separate [commandcode-cpa-plugin](https://github.com/tungmv/commandcode-cpa-plugin) repo:

```bash
git clone https://github.com/tungmv/commandcode-cpa-plugin ~/apps/commandcode-cpa-plugin
cd ~/apps/commandcode-cpa-plugin && chmod +x build.sh && ./build.sh
```

```yaml
plugins:
  enabled: true
  dir: "/home/YOU/apps/commandcode-cpa-plugin"
  configs:
    commandcode:
      enabled: true
      # Namespace exposed by this plugin's credentials/models. Match the
      # `prefix` on the openai-compatibility channel. Change it when running
      # two copies of the shim, so their models never collide.
      prefix: "commandcode"
```

Then give CPA a credential file so the dashboard can list it — `~/.config/cliproxyapi/auths/commandcode.json`:

```json
{
  "type": "commandcode",
  "base_url": "http://127.0.0.1:18611/v1",
  "accounts": [
    { "name": "main", "api_key": "cc_main", "label": "Command Code (main)" },
    { "name": "acc2", "api_key": "cc_acc2", "label": "Command Code (acc2)" }
  ]
}
```

One credential and one quota card appear per account. The plugin reads `base_url`/`api_key` from this file — **no secret is stored in `config.yaml`**.

### 4. pi

Load this repo as a pi package. The extension fetches the live catalog from CPA's `GET /v1/models` at startup, so there is no model snapshot to maintain:

```jsonc
// ~/.pi/agent/settings.json
{
  "packages": [
    "../path/to/pi-cpa-provider" // or an absolute path
  ]
}
```

Or try it for one run with `pi -e /path/to/pi-cpa-provider`.

The endpoint and key are discovered at startup, in this order: `CPA_BASE_URL` / `CPA_API_KEY`, then the `cpa` provider in `<agent-dir>/models.json`, then CLIProxyAPI's own `~/.config/cliproxyapi/config.yaml` (`server.host` / `server.port`) and `~/.config/cliproxyapi/api-key`. Nothing is compiled into the extension, and the live `/models` catalog always wins over a static `models` list. Override the discovered paths with `CPA_CONFIG` and `CPA_API_KEY_FILE`; set the agent directory with `PI_CODING_AGENT_DIR`.

pi namespaces every model by the `owned_by` CPA reports alongside each id. A bare CPA alias such as `grok-4.7` becomes `xai/grok-4.7`, and `commandcode/crux` becomes `command-code/crux`. Models whose `owned_by` is `commandcode` drop the redundant channel prefix, so the free aliases appear as `beam` and `flint`. Requests are rewritten back to CPA's exact alias, so always select the namespaced id in pi.

CPA's `/models` publishes no reasoning metadata, context limits, or effort levels, so for models it reports as `owned_by: "openrouter"` the extension also fetches OpenRouter's public catalog (best-effort; override with `CPA_OPENROUTER_MODELS_URL`) and takes reasoning support, supported efforts (mandatory reasoning hides pi's `off` level), context window, and max completion tokens from it, sending efforts in OpenRouter's `reasoning.effort` format rather than the OpenAI `reasoning_effort` pi would auto-detect for a loopback URL. If CPA ever publishes `reasoning`/`thinking_levels` per model, those win. Channels with neither (the native CPA providers) fall back to an id heuristic — `commandcode/` prefix or “reason/thinking” in the id — which misses reasoning models whose names carry neither word.

Without the extension, copy IDs verbatim from `GET /v1/models`: every compat channel is namespaced, so an OpenRouter model is `openrouter/<vendor>/<model>` (e.g. `openrouter/baidu/ernie-5.5-flash-preview:free`), never the bare upstream id. Prefixes are added per channel, not per vendor — a vendor slash inside the id is not a provider prefix.

## Distinguishing two deployments

There are two independent names, and they must match:

- `openai-compatibility[].name` identifies the upstream channel / credential provider (`openai-compatible-<name>`), and
- the shared `prefix` (channel `prefix` **and** plugin config `prefix`) is the model namespace clients use.

To run two shims side by side, give each a unique name *and* prefix, and point each credential file at its own shim `base_url`. The plugin advertises the prefix on its parsed credentials (so CPA strips it before proxying) and claims both provider keys, which keeps quota cards and model routing separate.

## Multi-account

`COMMANDCODE_ACCOUNTS=main=user_aaa,acc2=user_bbb,acc3=user_ccc`

- Each account is an independent subscription with its own credits and windows.
- Each gets a stable shim token `cc_<name>`. Presenting it as the bearer both authenticates **and selects** the account — no silent fallback to the wrong plan.
- Add one `api-key-entries` line per account in `config.yaml`; CPA's `routing.strategy: round-robin` then spreads requests.
- `/v1/quota` is per-account; `GET /v1/quota?all=1` aggregates with partial-failure tolerance.

**Failover**: on `401`/`403`/`429` the shim retries the request on another account, since credit exhaustion or a dead key may only affect one subscription. It deliberately does *not* fail over on 5xx or malformed requests — those are upstream's fault, not the key's.

The response header `x-commandcode-account` reports which account served the request (visible when calling the shim directly).

## Free models

Free-tier models bill **zero credits** and are ideal for smoke tests and agent loops. The pi extension exposes them under their `owned_by` namespace (`pi --list-models` is authoritative):

| Alias in pi | Upstream |
|---|---|
| `flint` | `recursive/flint-v1.1:free` |
| `beam` | `reflection/beam-contributor:free` |
| `command-code/glyph` | `stealth/glyph-cluster:free` |
| `command-code/tinsel` | `stealth/tinsel-alpha:free` |
| `command-code/crux` | `stealth/crux-alpha:free` |
| `command-code/subq` | `subquadratic/subq-savant-1.4:free` |
| `command-code/muse` | `meta/muse-ember-1.1:free` |

## Gotchas that will cost you an hour

- **Don't set a small `max_tokens`.** These are reasoning models. With `max_tokens: 32`, reasoning consumes the entire budget and you get a `200` with **empty `content`** and `finish_reason: stop`. Use ≥1024.
- **`/alpha/billing/*` lags ~60–90s.** A request you just made does not appear in the quota card immediately. This is upstream, not the shim.
- **The binding limit is usually the window, not the credits.** Each Go plan has a monthly credit balance *and* 5-hour/weekly sliding windows. A card showing 9.99 credits available can still be blocked by the 5-hour cap.
- **The version fingerprint drifts.** `COMMANDCODE_CLI_VERSION` defaults to `0.52.1`. If upstream starts rejecting requests, bump it to the current `command-code` npm version.
- **Quota lags reality** — same as above; don't refresh in a loop trying to confirm one request.

## Limitations

- `/alpha/generate` is undocumented and CLI-internal. Protocol drift is the main risk.
- Go-plan keys only. Pro+ keys can use CommandCode's official Provider API directly and do not need this shim.
- The shim does not implement image input over the generate wire (attachment service is vendor-durable only); `image_url` parts degrade to a text marker.
- No server-side tool execution: the gateway returns tool calls, your client runs them.

## Layout

```
shim/app.mjs              OpenAI-compatible ⇄ /alpha/generate translator
commandcode2api.service   systemd --user unit
.env.example              config template
docs/configuration.md     full config reference
```

The CPA plugin (quota, credentials, model registration) and its `abi_test.c` harness now live in [commandcode-cpa-plugin](https://github.com/tungmv/commandcode-cpa-plugin).

## License

MIT. Not affiliated with CommandCode or CLIProxyAPI. Your account and its terms apply.
