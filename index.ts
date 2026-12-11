import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import type { ExtensionAPI, ProviderModelConfig } from "@earendil-works/pi-coding-agent";
import type { RefreshModelsContext } from "@earendil-works/pi-ai";
import { streamSimpleOpenAICompletions } from "@earendil-works/pi-ai/compat";

const PROVIDER_ID = "cpa";
const PROVIDER_NAME = "CPA (Command Code)";
const DEFAULT_BASE_URL = "http://127.0.0.1:8317/v1";

const CATALOG_TTL_MS = 5 * 60 * 1000;
const STARTUP_FETCH_TIMEOUT_MS = 2_000;
const OPENROUTER_FETCH_TIMEOUT_MS = 4_000;
const DEFAULT_OPENROUTER_MODELS_URL = "https://openrouter.ai/api/v1/models";

type CpaSettings = { baseUrl: string; apiKey?: string };

type RemoteModel = {
	id: string;
	owned_by?: string;
	context_length?: number;
	max_context_length?: number;
	max_output_tokens?: number;
	reasoning?: boolean;
	thinking_levels?: string[];
};

/** The slice of OpenRouter's public catalog (`GET /api/v1/models`) pi needs. */
type OpenRouterModel = {
	id: string;
	context_length?: number;
	top_provider?: { context_length?: number; max_completion_tokens?: number | null };
	/** Present only on reasoning models; omitted for non-reasoning models. */
	reasoning?: {
		mandatory?: boolean;
		/** Null/absent means every gateway effort is accepted. */
		supported_efforts?: string[] | null;
	};
};

/** CPA model plus the exact id CPA expects on the wire. */
type CpaModel = ProviderModelConfig & { cpaId?: string };

function readText(path: string): string | undefined {
	try {
		return readFileSync(path, "utf8");
	} catch {
		return undefined;
	}
}

function readJson(path: string): unknown {
	const text = readText(path);
	if (!text) return undefined;
	try {
		return JSON.parse(text);
	} catch {
		return undefined;
	}
}

function envValue(name: string): string | undefined {
	const value = process.env[name]?.trim();
	return value ? value : undefined;
}

function expandPath(value: string): string {
	if (value === "~") return homedir();
	return value.startsWith("~/") ? join(homedir(), value.slice(2)) : value;
}

/** Expand the `$NAME` / `${NAME}` references supported by pi configuration. */
function expandEnv(value: string | undefined): string | undefined {
	if (!value) return undefined;
	const trimmed = value.trim();
	if (!trimmed) return undefined;
	if (trimmed.startsWith("$$")) return trimmed.slice(1);
	if (trimmed.startsWith("$!")) return trimmed.slice(1);
	const reference = /^\$(?:\{([A-Za-z_][A-Za-z0-9_]*)\}|([A-Za-z_][A-Za-z0-9_]*))$/.exec(trimmed);
	if (reference) return envValue(reference[1] ?? reference[2] ?? "");
	// Do not execute `!command` values from configuration inside the extension.
	if (trimmed.startsWith("!")) return undefined;
	return trimmed;
}

/** Read host/port from CLIProxyAPI's own config so the extension follows it. */
function cpaConfigBaseUrl(configText: string | undefined): string | undefined {
	if (!configText) return undefined;
	const server = /^server:[ \t]*\n((?:[ \t]+[^\n]*(?:\n|$))*)/m.exec(configText)?.[1] ?? configText;
	const port = /^[ \t]+port:[ \t]*["']?(\d{1,5})["']?/m.exec(server)?.[1];
	if (!port) return undefined;
	let host = /^[ \t]+host:[ \t]*["']?([^"'\s#]+)["']?/m.exec(server)?.[1] ?? "127.0.0.1";
	if (host === "0.0.0.0" || host === "::" || host === "[::]") host = "127.0.0.1";
	const formatted = host.includes(":") && !host.startsWith("[") ? `[${host}]` : host;
	return `http://${formatted}:${port}/v1`;
}

function normalizeBaseUrl(value: string): string {
	const raw = value.trim().replace(/\/+$/, "");
	try {
		const url = new URL(raw);
		if (url.pathname === "" || url.pathname === "/") url.pathname = "/v1";
		return url.toString().replace(/\/$/, "");
	} catch {
		return raw;
	}
}

/**
 * Endpoint and key are user configuration, not source constants. Priority:
 * `CPA_*` environment variables, the `cpa` provider in pi's `models.json`, then
 * CLIProxyAPI's own files (`config.yaml` for host/port, `api-key` for auth).
 */
function resolveSettings(): CpaSettings {
	const agentDir = expandPath(envValue("PI_CODING_AGENT_DIR") ?? join(homedir(), ".pi/agent"));
	const modelsJson = readJson(join(agentDir, "models.json")) as
		| { providers?: Record<string, { baseUrl?: unknown; apiKey?: unknown }> }
		| undefined;
	const provider = modelsJson?.providers?.[PROVIDER_ID];
	const configuredBaseUrl = expandEnv(typeof provider?.baseUrl === "string" ? provider.baseUrl : undefined);
	const configuredApiKey = expandEnv(typeof provider?.apiKey === "string" ? provider.apiKey : undefined);

	const cpaDir = join(envValue("XDG_CONFIG_HOME") ?? join(homedir(), ".config"), "cliproxyapi");
	const configPath = expandPath(envValue("CPA_CONFIG") ?? join(cpaDir, "config.yaml"));
	const keyPath = expandPath(envValue("CPA_API_KEY_FILE") ?? join(cpaDir, "api-key"));

	const baseUrl = normalizeBaseUrl(
		envValue("CPA_BASE_URL") ?? configuredBaseUrl ?? cpaConfigBaseUrl(readText(configPath)) ?? DEFAULT_BASE_URL,
	);
	const apiKey = envValue("CPA_API_KEY") ?? configuredApiKey ?? (readText(keyPath)?.trim() || undefined);
	return { baseUrl, apiKey };
}

const SETTINGS = resolveSettings();
const MODELS_URL = `${SETTINGS.baseUrl}/models`;

/**
 * CPA channels namespace their aliases (`commandcode/...`). The owner reported by
 * `/models` is the real namespace, so strip the channel prefix before applying it.
 */
function stripChannelPrefix(id: string): string {
	const prefix = "commandcode/";
	return id.startsWith(prefix) ? id.slice(prefix.length) : id;
}

/**
 * `owned_by` gives every model a stable namespace in pi. Keep an id that already
 * carries its owner (e.g. `openrouter/...`), and never double-prefix. Models
 * owned by `commandcode` drop the redundant channel prefix (`beam`, `flint`);
 * `cpaId` still routes them to `commandcode/beam` on the wire.
 */
function piModelId(remote: RemoteModel): string {
	const base = stripChannelPrefix(remote.id);
	const owner = remote.owned_by?.trim();
	if (!owner) return base;
	if (owner === "commandcode") return base;
	if (base === owner || base.startsWith(`${owner}/`)) return base;
	return `${owner}/${base}`;
}

const PI_THINKING_LEVELS = ["off", "minimal", "low", "medium", "high", "xhigh", "max"] as const;

/** Every effort OpenRouter's gateway accepts when a model lists none explicitly. */
const ALL_GATEWAY_EFFORTS = ["none", "minimal", "low", "medium", "high", "xhigh", "max"];

/**
 * pi's thinking levels mapped to the effort values a provider accepts. A level
 * the provider does not offer maps to null, which hides it in pi rather than
 * sending a value the relay would reject; pi clamps a stored level that is
 * hidden to the closest offered one. `off` is only offered (as `"none"`) when
 * the provider accepts it and reasoning is not mandatory.
 */
function thinkingLevelMapForEfforts(
	efforts: readonly string[],
	mandatory: boolean,
): Record<string, string | null> {
	const offered = new Set(efforts);
	const map: Record<string, string | null> = {};
	for (const level of PI_THINKING_LEVELS) {
		map[level] =
			level === "off"
				? !mandatory && offered.has("none")
					? "none"
					: null
				: offered.has(level)
					? level
					: null;
	}
	return map;
}

function makeModel(remote: RemoteModel, openRouter?: ReadonlyMap<string, OpenRouterModel>): CpaModel {
	const id = piModelId(remote);
	const owner = remote.owned_by?.trim();
	const upstream = owner === "openrouter" ? openRouter?.get(remote.id) : undefined;
	const contextWindow =
		remote.max_context_length ||
		upstream?.top_provider?.context_length ||
		upstream?.context_length ||
		remote.context_length ||
		128_000;
	const upstreamMax = upstream?.top_provider?.max_completion_tokens;
	const maxTokens =
		remote.max_output_tokens ||
		(upstreamMax ? Math.min(upstreamMax, contextWindow) : Math.min(32_768, contextWindow));
	// CPA-published fields are authoritative when present. CPA's /models strips
	// them today, so for openrouter-owned models the fallback is OpenRouter's own
	// catalog (its `reasoning` object is omitted for non-reasoning models). The id
	// heuristic only covers channels that publish nothing, e.g. native CPA
	// providers whose models carry no reasoning metadata anywhere.
	let reasoning: boolean;
	let thinkingLevelMap: Record<string, string | null> | undefined;
	const published = remote.reasoning ?? (remote.thinking_levels !== undefined ? true : undefined);
	if (published !== undefined) {
		reasoning = published;
		if (reasoning && remote.thinking_levels?.length) {
			thinkingLevelMap = thinkingLevelMapForEfforts(remote.thinking_levels, false);
		}
	} else if (upstream) {
		reasoning = upstream.reasoning !== undefined;
		if (upstream.reasoning) {
			thinkingLevelMap = thinkingLevelMapForEfforts(
				upstream.reasoning.supported_efforts ?? ALL_GATEWAY_EFFORTS,
				upstream.reasoning.mandatory ?? false,
			);
		}
	} else {
		reasoning = remote.id.startsWith("commandcode/") || /reason|thinking/i.test(remote.id);
	}
	return {
		type: "chat",
		id,
		name: id,
		reasoning,
		input: ["text"],
		cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
		contextWindow,
		maxTokens,
		...(thinkingLevelMap ? { thinkingLevelMap } : {}),
		// CPA listens on loopback, so pi would auto-detect the OpenAI effort
		// format (reasoning_effort); OpenRouter-routed models need its own
		// reasoning.effort format, which accepts the full minimal..max range.
		...(owner === "openrouter" ? { compat: { thinkingFormat: "openrouter" } } : {}),
		cpaId: remote.id,
	} as CpaModel;
}

/** The CPA id to send for a pi model, which may carry an `owned_by` prefix. */
function wireId(model: { id: string }): string {
	const cpaId = (model as { cpaId?: unknown }).cpaId;
	return typeof cpaId === "string" && cpaId.length > 0 ? cpaId : model.id;
}

/**
 * OpenRouter's public catalog, keyed by model id. Best-effort enrichment:
 * any failure (offline, timeout, HTTP error) yields undefined and models fall
 * back to CPA-published fields or the id heuristic.
 */
async function fetchOpenRouterCatalog(signal: AbortSignal): Promise<Map<string, OpenRouterModel> | undefined> {
	const url = envValue("CPA_OPENROUTER_MODELS_URL") ?? DEFAULT_OPENROUTER_MODELS_URL;
	const controller = new AbortController();
	const timer = setTimeout(() => controller.abort(), OPENROUTER_FETCH_TIMEOUT_MS);
	const onAbort = () => controller.abort();
	signal.addEventListener("abort", onAbort, { once: true });
	try {
		const response = await fetch(url, {
			headers: { Accept: "application/json" },
			signal: controller.signal,
		});
		if (!response.ok) return undefined;
		const body = (await response.json()) as { data?: OpenRouterModel[] } | OpenRouterModel[];
		const list = Array.isArray(body) ? body : (body.data ?? []);
		const byId = new Map<string, OpenRouterModel>();
		for (const model of list) if (model?.id) byId.set(model.id, model);
		return byId;
	} catch {
		return undefined;
	} finally {
		clearTimeout(timer);
		signal.removeEventListener("abort", onAbort);
	}
}

async function fetchCatalog(signal: AbortSignal): Promise<CpaModel[]> {
	const headers: Record<string, string> = { Accept: "application/json" };
	if (SETTINGS.apiKey) headers.Authorization = `Bearer ${SETTINGS.apiKey}`;
	const response = await fetch(MODELS_URL, { headers, signal });
	if (!response.ok) throw new Error(`CPA /models failed: HTTP ${response.status}`);
	const body = (await response.json()) as { data?: RemoteModel[] } | RemoteModel[];
	const list = (Array.isArray(body) ? body : (body.data ?? [])).filter((m) => m?.id);
	const openRouter = list.some((m) => m.owned_by?.trim() === "openrouter")
		? await fetchOpenRouterCatalog(signal)
		: undefined;
	return list.map((m) => makeModel(m, openRouter));
}

/** True when the persisted snapshot has the same model ids as the live catalog. */
function catalogMatches(stored: readonly CpaModel[] | undefined, live: readonly CpaModel[] | undefined): boolean {
	if (!stored?.length || !live?.length || stored.length !== live.length) return false;
	const ids = new Set(live.map((model) => model.id));
	return stored.every((model) => ids.has(model.id));
}

/**
 * Fetch the catalog while the extension factory runs so the models are present
 * for startup and `pi --list-models`, not only after a runtime refresh.
 */
async function fetchCatalogAtStartup(): Promise<CpaModel[] | undefined> {
	if (process.env.PI_OFFLINE === "1" || process.env.PI_OFFLINE === "true") return undefined;
	const controller = new AbortController();
	const timer = setTimeout(() => controller.abort(), STARTUP_FETCH_TIMEOUT_MS);
	try {
		return await fetchCatalog(controller.signal);
	} catch {
		return undefined;
	} finally {
		clearTimeout(timer);
	}
}

export default async function (pi: ExtensionAPI) {
	let live = await fetchCatalogAtStartup();

	pi.registerProvider(PROVIDER_ID, {
		name: PROVIDER_NAME,
		baseUrl: SETTINGS.baseUrl,
		api: "openai-completions",
		apiKey: SETTINGS.apiKey ?? "$CPA_API_KEY",
		authHeader: true,
		models: live,
		/**
		 * pi displays and routes `owned_by/model`, but CPA only knows the original
		 * id. Rewrite the request body to that id and keep the prefixed model in the
		 * assistant message, so sessions and the model picker stay consistent.
		 */
		streamSimple(model, context, options) {
			const cpaId = wireId(model);
			const previous = options?.onPayload;
			return streamSimpleOpenAICompletions(
				model as never,
				context,
				{
					...options,
					onPayload: async (payload: unknown, payloadModel: unknown) => {
						const next = { ...(payload as Record<string, unknown>), model: cpaId };
						const replaced = previous ? await previous(next, payloadModel as never) : undefined;
						return replaced ?? next;
					},
				} as never,
			);
		},
		async refreshModels(context: RefreshModelsContext) {
			const stored = context.stored?.models as CpaModel[] | undefined;
			// A startup fetch is always fresh; use the stored snapshot only when it
			// could not run (offline or timeout).
			if (!live?.length && stored?.length) live = stored;
			if (!context.allowNetwork || context.signal.aborted) return live ?? [];
			const checkedAt = context.stored?.checkedAt;
			const fresh = Boolean(checkedAt && Date.now() - checkedAt < CATALOG_TTL_MS);
			if (!context.force && fresh && catalogMatches(stored, live)) return live ?? [];
			try {
				const fetched = await fetchCatalog(context.signal);
				if (context.signal.aborted) return live ?? [];
				live = fetched;
				await context.publish({ persist: { models: fetched as never, checkedAt: Date.now() } });
				return fetched;
			} catch {
				return live ?? [];
			}
		},
	});
}
