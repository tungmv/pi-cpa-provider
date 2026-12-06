package main

/*
CLIProxyAPI quota provider plugin for Command Code (commandcode.ai) Go-plan keys.

Pure C ABI + JSON envelope, so it needs no dependency on the CLIProxyAPI module:
the host only exchanges bytes with us. Only the quota_provider capability is
declared — inference keeps flowing through the openai-compatibility channel that
already exists in config.yaml.

The compat auth's API key arrives in QuotaFetchRequest.Attributes["api_key"], so
the key is read from the credential itself and never duplicated in plugin config.

Build (on the target, x86_64):
  CGO_ENABLED=1 go build -buildmode=c-shared -o commandcode.so .
*/

/*
#include <stdint.h>
#include <stdlib.h>

typedef struct {
	void* ptr;
	size_t len;
} cliproxy_buffer;

typedef int (*cliproxy_host_call_fn)(void*, const char*, const uint8_t*, size_t, cliproxy_buffer*);
typedef void (*cliproxy_host_free_fn)(void*, size_t);

typedef struct {
	uint32_t abi_version;
	void* host_ctx;
	cliproxy_host_call_fn call;
	cliproxy_host_free_fn free_buffer;
} cliproxy_host_api;

typedef int (*cliproxy_plugin_call_fn)(char*, uint8_t*, size_t, cliproxy_buffer*);
typedef void (*cliproxy_plugin_free_fn)(void*, size_t);
typedef void (*cliproxy_plugin_shutdown_fn)(void);

typedef struct {
	uint32_t abi_version;
	cliproxy_plugin_call_fn call;
	cliproxy_plugin_free_fn free_buffer;
	cliproxy_plugin_shutdown_fn shutdown;
} cliproxy_plugin_api;

extern int cliproxyPluginCall(char*, uint8_t*, size_t, cliproxy_buffer*);
extern void cliproxyPluginFree(void*, size_t);
extern void cliproxyPluginShutdown(void);
*/
import "C"

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"
)

var debugTrace = os.Getenv("COMMANDCODE_PLUGIN_DEBUG") == "1"

const (
	// Mirrors sdk/pluginabi: native export shape and the plugin.register JSON contract.
	abiVersion    uint32 = 1
	schemaVersion uint32 = 10

	// The provider key CPA synthesizes for an openai-compatibility entry named
	// "commandcode" is util.OpenAICompatibleProviderKey(name) = "openai-compatible-" + lower(name).
	// Declaring it under supported_providers is what binds this quota card to that credential.
	providerKey   = "openai-compatible-commandcode"
	pluginID      = "commandcode"
	defaultBase   = "https://api.commandcode.ai"
	defaultClient = "0.52.1"
)

// Method names from sdk/pluginabi/types.go.
const (
	mRegister     = "plugin.register"
	mQuiesce      = "plugin.quiesce"
	mReconfigure  = "plugin.reconfigure"
	mShutdown     = "plugin.shutdown"
	mQuotaIdent   = "quota.identifier"
	mQuotaDesc    = "quota.describe"
	mQuotaFetch   = "quota.fetch"
	mQuotaReset   = "quota.reset"
	mAuthIdent    = "auth.identifier"
	mAuthParse    = "auth.parse"
	mAuthLogin    = "auth.login.start"
	mAuthPoll     = "auth.login.poll"
	mAuthRefresh  = "auth.refresh"
	mModelStatic  = "model.static"
	mModelForAuth = "model.for_auth"
)

var (
	baseURL   atomic.Value // string
	cliVer    atomic.Value // string
	shutdownF atomic.Bool
)

func cfgString(store *atomic.Value, def string) string {
	if v, ok := store.Load().(string); ok && strings.TrimSpace(v) != "" {
		return v
	}
	return def
}

func init() {
	baseURL.Store(defaultBase)
	cliVer.Store(defaultClient)
}

// ---- ABI types (mirrors sdk/pluginapi JSON) -------------------------------

type envelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *envelopeErr    `json:"error,omitempty"`
}

type envelopeErr struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type metadata struct {
	Name             string `json:"Name"`
	Version          string `json:"Version"`
	Author           string `json:"Author"`
	GitHubRepository string `json:"GitHubRepository"`
}

type capabilities struct {
	ModelProvider bool `json:"model_provider"`
	QuotaProvider bool `json:"quota_provider"`
	AuthProvider  bool `json:"auth_provider"`
}

type registration struct {
	SchemaVersion uint32       `json:"schema_version"`
	Metadata      metadata     `json:"metadata"`
	Capabilities  capabilities `json:"capabilities"`
}

type authData struct {
	Provider   string            `json:"provider"`
	ID         string            `json:"id,omitempty"`
	FileName   string            `json:"file_name,omitempty"`
	Label      string            `json:"label,omitempty"`
	Metadata   map[string]any    `json:"metadata,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

// CPA marshals AuthParseRequest with Go field names (no json tags upstream), so the
// wire uses PascalCase. Accept both spellings so a future tag change can't break it.
type authParseRequest struct {
	Provider string `json:"Provider"`
	Path     string `json:"Path"`
	FileName string `json:"FileName"`
	RawJSON  []byte `json:"RawJSON"`
}

type authParseResponse struct {
	Handled bool     `json:"handled"`
	Auth    authData `json:"auth"`
}

// An auth file may carry several accounts; each becomes its own credential so
// CPA can route and show quota per subscription.
type authParseMultiResponse struct {
	Handled bool       `json:"handled"`
	Auths   []authData `json:"auths"`
}

const defaultBaseURL = "http://127.0.0.1:18611/v1"

type identifierResponse struct {
	Identifier string `json:"identifier"`
}

type describeResponse struct {
	SupportedProviders []string `json:"supported_providers,omitempty"`
	DisplayName        string   `json:"display_name,omitempty"`
	SupportsReset      bool     `json:"supports_reset,omitempty"`
}

type fetchRequest struct {
	AuthIndex   string            `json:"auth_index"`
	AuthID      string            `json:"auth_id"`
	Provider    string            `json:"provider"`
	Metadata    map[string]any    `json:"metadata"`
	Attributes  map[string]string `json:"attributes"`
	StorageJSON []byte            `json:"storage_json"`
}

type subscription struct {
	Plan     string `json:"plan,omitempty"`
	TierName string `json:"tierName,omitempty"`
}

type bucket struct {
	Window            string  `json:"window,omitempty"`
	RemainingFraction float64 `json:"remainingFraction"`
	ResetTime         string  `json:"resetTime,omitempty"`
	Description       string  `json:"description,omitempty"`
}

type group struct {
	DisplayName string   `json:"displayName,omitempty"`
	Buckets     []bucket `json:"buckets,omitempty"`
}

type metric struct {
	Key      string  `json:"key"`
	Label    string  `json:"label"`
	Value    float64 `json:"value"`
	Unit     string  `json:"unit,omitempty"`
	Format   string  `json:"format,omitempty"`
	Currency string  `json:"currency,omitempty"`
}

type fetchResponse struct {
	Subscription       *subscription `json:"subscription,omitempty"`
	Summary            []metric      `json:"summary,omitempty"`
	ServerTimeOffsetMs int64         `json:"serverTimeOffsetMs,omitempty"`
	Groups             []group       `json:"groups,omitempty"`
}

// ---- commandcode2api /v1/quota shape --------------------------------------

type quotaWindow struct {
	Used      float64 `json:"used"`
	Cap       float64 `json:"cap"`
	Remaining float64 `json:"remaining"`
	ResetsAt  string  `json:"resets_at"`
	Exceeded  bool    `json:"exceeded"`
}

type quotaEnvelope struct {
	Credits struct {
		Available float64 `json:"available"`
		Monthly   float64 `json:"monthly"`
	} `json:"credits"`
	Windows struct {
		FiveHour *quotaWindow `json:"five_hour"`
		Weekly   *quotaWindow `json:"weekly"`
	} `json:"windows"`
	Period struct {
		Requests  int64   `json:"requests"`
		TokensIn  int64   `json:"tokens_in"`
		TokensOut int64   `json:"tokens_out"`
		UsdCost   float64 `json:"usd_market_cost"`
	} `json:"period"`
}

// modelCatalog mirrors app.mjs MODELS. Keep in step when the roster changes.
var modelCatalog = []struct {
	name  string
	alias string
	ctx   int64
	max   int64
	input []string
}{
	{"deepseek/deepseek-v4.1-flash", "commandcode/deepseek-v4.1-flash", 1000000, 131072, []string{"text"}},
	{"deepseek/deepseek-v4.1-flash-fast", "commandcode/deepseek-v4.1-flash-fast", 1000000, 131072, []string{"text"}},
	{"deepseek/deepseek-v4.1-flash-ultrafast", "commandcode/deepseek-v4.1-flash-ultrafast", 1048576, 131072, []string{"text"}},
	{"deepseek/deepseek-v4-pro", "commandcode/deepseek-v4-pro", 1000000, 131072, []string{"text"}},
	{"deepseek/deepseek-v4-flash", "commandcode/deepseek-v4-flash", 1000000, 131072, []string{"text"}},
	{"moonshotai/Kimi-K3", "commandcode/kimi-k3", 1000000, 65536, []string{"text", "image"}},
	{"moonshotai/Kimi-K2.7-Code", "commandcode/kimi-k2.7-code", 256000, 65536, []string{"text", "image"}},
	{"moonshotai/Kimi-K2.7-Code-Highspeed", "commandcode/kimi-k2.7-code-highspeed", 262000, 65536, []string{"text", "image"}},
	{"moonshotai/Kimi-K2.6", "commandcode/kimi-k2.6", 256000, 65536, []string{"text", "image"}},
	{"moonshotai/Kimi-K2.5", "commandcode/kimi-k2.5", 256000, 65536, []string{"text", "image"}},
	{"zai-org/GLM-5.2", "commandcode/glm-5.2", 1000000, 131072, []string{"text"}},
	{"zai-org/GLM-5.2-Fast", "commandcode/glm-5.2-fast", 1000000, 65536, []string{"text"}},
	{"zai-org/GLM-5.1", "commandcode/glm-5.1", 200000, 32768, []string{"text"}},
	{"zai-org/GLM-5", "commandcode/glm-5", 200000, 32768, []string{"text"}},
	{"MiniMaxAI/MiniMax-M3", "commandcode/minimax-m3", 1000000, 131072, []string{"text", "image"}},
	{"MiniMaxAI/MiniMax-M2.7", "commandcode/minimax-m2.7", 200000, 65536, []string{"text"}},
	{"MiniMaxAI/MiniMax-M2.5", "commandcode/minimax-m2.5", 200000, 65536, []string{"text"}},
	{"xiaomi/mimo-v2.5-pro", "commandcode/mimo-v2.5-pro", 1000000, 131072, []string{"text"}},
	{"xiaomi/mimo-v2.5", "commandcode/mimo-v2.5", 1000000, 131072, []string{"text"}},
	{"Qwen/Qwen3.7-Max", "commandcode/qwen3.7-max", 1000000, 131072, []string{"text"}},
	{"Qwen/Qwen3.7-Plus", "commandcode/qwen3.7-plus", 1000000, 131072, []string{"text", "image"}},
	{"Qwen/Qwen3.6-Max-Preview", "commandcode/qwen3.6-max-preview", 200000, 32768, []string{"text"}},
	{"Qwen/Qwen3.6-Plus", "commandcode/qwen3.6-plus", 200000, 32768, []string{"text"}},
	{"stepfun/Step-3.7-Flash", "commandcode/step-3.7-flash", 256000, 65536, []string{"text", "image"}},
	{"stepfun/Step-3.5-Flash", "commandcode/step-3.5-flash", 1000000, 131072, []string{"text"}},
	{"tencent/Hy3", "commandcode/hy3", 262144, 65536, []string{"text"}},
	{"nvidia/nemotron-3-ultra-550b-a55b", "commandcode/nemotron-3-ultra", 1000000, 131072, []string{"text"}},
	{"thinkingmachines/inkling", "commandcode/inkling", 256000, 65536, []string{"text", "image"}},
}

// ---- Plugin entry points --------------------------------------------------

func main() {}

//export cliproxy_plugin_init
func cliproxy_plugin_init(host *C.cliproxy_host_api, plugin *C.cliproxy_plugin_api) C.int {
	if plugin == nil {
		return 1
	}
	plugin.abi_version = C.uint32_t(abiVersion)
	plugin.call = C.cliproxy_plugin_call_fn(C.cliproxyPluginCall)
	plugin.free_buffer = C.cliproxy_plugin_free_fn(C.cliproxyPluginFree)
	plugin.shutdown = C.cliproxy_plugin_shutdown_fn(C.cliproxyPluginShutdown)
	return 0
}

//export cliproxyPluginCall
func cliproxyPluginCall(method *C.char, request *C.uint8_t, requestLen C.size_t, response *C.cliproxy_buffer) C.int {
	if response != nil {
		response.ptr = nil
		response.len = 0
	}
	if method == nil {
		writeResponse(response, errorEnvelope("invalid_method", "method is required"))
		return 1
	}
	var raw []byte
	if request != nil && requestLen > 0 {
		raw = C.GoBytes(unsafe.Pointer(request), C.int(requestLen))
	}
	out, errHandle := handleMethod(C.GoString(method), raw)
	if debugTrace {
		// Opt-in tracing: shows exactly which RPCs the host drives and with what.
		func() {
			const maxShow = 700
			req := string(raw)
			if len(req) > maxShow {
				req = req[:maxShow] + "…"
			}
			resp := string(out)
			if len(resp) > 300 {
				resp = resp[:300] + "…"
			}
			fmt.Fprintf(os.Stderr, "[commandcode plugin] %s req=%dB resp=%dB err=%v\n  REQ: %s\n  RESP: %s\n", C.GoString(method), len(raw), len(out), errHandle, req, resp)
		}()
	}
	if errHandle != nil {
		writeResponse(response, errorEnvelope("plugin_error", errHandle.Error()))
		return 1
	}
	writeResponse(response, out)
	return 0
}

//export cliproxyPluginFree
func cliproxyPluginFree(ptr unsafe.Pointer, length C.size_t) {
	if ptr != nil {
		C.free(ptr)
	}
}

//export cliproxyPluginShutdown
func cliproxyPluginShutdown() { shutdownF.Store(true) }

func handleMethod(method string, request []byte) ([]byte, error) {
	switch method {
	case mRegister, mReconfigure:
		// Plugin config may override the upstream base URL / CLI version.
		base, ver := parseConfig(request)
		if base != "" {
			baseURL.Store(base)
		}
		if ver != "" {
			cliVer.Store(ver)
		}
		return okEnvelope(registration{
			SchemaVersion: schemaVersion,
			Metadata: metadata{
				Name:             pluginID,
				Version:          "1.0.0",
				Author:           "tungmv",
				GitHubRepository: "https://github.com/tungmv/pi-cpa-provider",
			},
			Capabilities: capabilities{ModelProvider: true, QuotaProvider: true, AuthProvider: true},
		})
	case mQuiesce, mShutdown:
		return okEnvelope(map[string]any{})
	case mQuotaIdent:
		return okEnvelope(identifierResponse{Identifier: pluginID})
	case mAuthIdent:
		return okEnvelope(identifierResponse{Identifier: pluginID})
	case mAuthParse:
		return parseAuth(request)
	case mModelStatic, mModelForAuth:
		return modelsResponse(), nil
	case mAuthLogin, mAuthPoll, mAuthRefresh:
		return errorEnvelope("unsupported", "no interactive login needed; drop a credential file into the auth dir"), nil
	case mQuotaDesc:
		return okEnvelope(describeResponse{
			SupportedProviders: []string{providerKey},
			DisplayName:        "Command Code",
			SupportsReset:      false,
		})
	case mQuotaFetch:
		return fetchQuota(request)
	case mQuotaReset:
		return errorEnvelope("unsupported", "Command Code does not support quota reset"), nil
	default:
		return errorEnvelope("unknown_method", "unknown method: "+method), nil
	}
}

// plugin.reconfigure hands us the plugin's own YAML subtree; parse just the two
// scalar overrides we honour, tolerating any shape.
func parseConfig(raw []byte) (base, ver string) {
	var doc struct {
		BaseURL    string `json:"base_url"`
		BaseURLCam string `json:"baseUrl"`
		CLIVersion string `json:"cli_version"`
		Version    string `json:"version"`
	}
	// config_yaml is bytes of YAML; a JSON decode will usually fail, which is fine.
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &doc)
	}
	base = strings.TrimRight(strings.TrimSpace(firstNonEmpty(doc.BaseURL, doc.BaseURLCam)), "/")
	ver = strings.TrimSpace(firstNonEmpty(doc.CLIVersion, doc.Version))
	return base, ver
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// ---- Quota fetch ----------------------------------------------------------

// A tiny real auth file lets the quota dashboard list these credentials: CPA's
// /v8/management/credentials endpoint enumerates auth *files*, and config-based
// openai-compatibility keys are runtime-only so they never appear there. The
// file is inert for inference (the compat channel still serves models); it only
// carries the shim base URL + per-account tokens so each quota card finds its data.
//
// Single account:
//
//	{"type":"commandcode", "base_url":"http://127.0.0.1:18611/v1",
//	 "api_key":"cc_main", "label":"Command Code"}
//
// Several accounts, each becoming its own credential:
//
//	{"type":"commandcode", "base_url":"http://127.0.0.1:18611/v1",
//	 "accounts":[{"name":"main","api_key":"cc_main"},
//	             {"name":"backup","api_key":"cc_backup"}]}
func parseAuth(request []byte) ([]byte, error) {
	var req authParseRequest
	if len(request) == 0 {
		return okEnvelope(authParseResponse{})
	}
	_ = json.Unmarshal(request, &req)
	if req.Provider != pluginID {
		return okEnvelope(authParseResponse{})
	}

	var doc struct {
		Type     string `json:"type"`
		BaseURL  string `json:"base_url"`
		APIKey   string `json:"api_key"`
		Label    string `json:"label"`
		Accounts []struct {
			Name   string `json:"name"`
			APIKey string `json:"api_key"`
			Label  string `json:"label"`
		} `json:"accounts"`
	}
	if errJSON := json.Unmarshal(req.RawJSON, &doc); errJSON != nil {
		return errorEnvelope("invalid_auth_file", errJSON.Error()), nil
	}
	base := firstNonEmpty(doc.BaseURL, defaultBaseURL)

	build := func(name, token, label, id, fileName string) authData {
		return authData{
			Provider: pluginID,
			ID:       id,
			FileName: fileName,
			Label:    firstNonEmpty(label, name, "Command Code"),
			Attributes: map[string]string{
				"path":         req.Path,
				"source":       req.Path,
				"base_url":     base,
				"api_key":      token,
				"account":      name,
				"runtime_only": "true",
			},
			Metadata: map[string]any{
				"type":  pluginID,
				"email": firstNonEmpty(label, name, "Command Code Go plan"),
			},
		}
	}

	// Multi-account file: one credential per declared account.
	if len(doc.Accounts) > 0 {
		out := make([]authData, 0, len(doc.Accounts))
		for i, acct := range doc.Accounts {
			name := firstNonEmpty(acct.Name, "account"+itoa(i+1))
			out = append(out, build(
				name,
				firstNonEmpty(acct.APIKey, "cc_"+name),
				firstNonEmpty(acct.Label, "Command Code "+name),
				req.Path+"#"+name,
				name+".json",
			))
		}
		return okEnvelope(authParseMultiResponse{Handled: true, Auths: out})
	}

	// Single-account file keeps working unchanged.
	name := firstNonEmpty(doc.Label, "default")
	return okEnvelope(authParseResponse{Handled: true, Auth: build(name, doc.APIKey, doc.Label, req.Path, req.FileName)})
}

// Advertise the shared roster so routing and model lists stay identical for
// every account; the shim serves the same catalog regardless of which key is
// used, only the credit balance differs.
func modelsResponse() []byte {
	models := make([]map[string]any, 0, len(modelCatalog))
	for _, m := range modelCatalog {
		models = append(models, map[string]any{
			"ID":                       m.alias,
			"Object":                   "model",
			"OwnedBy":                  "command-code",
			"Name":                     m.name,
			"ContextLength":            m.ctx,
			"MaxCompletionTokens":      m.max,
			"SupportedInputModalities": m.input,
		})
	}
	raw, _ := okEnvelope(map[string]any{"Provider": pluginID, "Models": models})
	return raw
}

func fetchQuota(request []byte) ([]byte, error) {
	var req fetchRequest
	if len(request) > 0 {
		_ = json.Unmarshal(request, &req)
	}
	// The quota card comes from the local commandcode2api shim, not from CommandCode
	// directly: the shim is the only component holding the real user_... key. The
	// credential's api_key attribute is just the loopback token CPA uses to reach the
	// shim, so dialling CommandCode with it returns 401.
	//
	// attrs["base_url"] is the compat channel URL, e.g. http://127.0.0.1:18611/v1;
	// quota is served one level up at /v1/quota.
	// The host forwards the raw auth file as StorageJSON, and only exposes a
	// subset of the parsed attributes in the list endpoint. Read the file first.
	var doc struct {
		BaseURL string `json:"base_url"`
		APIKey  string `json:"api_key"`
	}
	if len(req.StorageJSON) > 0 {
		_ = json.Unmarshal(req.StorageJSON, &doc)
	}
	base := strings.TrimSpace(firstNonEmpty(doc.BaseURL, req.Attributes["base_url"]))
	token := strings.TrimSpace(firstNonEmpty(doc.APIKey, req.Attributes["api_key"]))
	base = strings.TrimSuffix(strings.TrimRight(base, "/"), "/v1")
	if base == "" {
		return errorEnvelope("no_credential", "base_url not present on credential"), nil
	}

	q, errQ := getJSON[quotaEnvelope](base+"/v1/quota", token)
	if errQ != nil {
		return errorEnvelope("upstream_error", errQ.Error()), nil
	}

	buckets := make([]bucket, 0, 2)
	appendBucket(&buckets, "5h", q.Windows.FiveHour)
	appendBucket(&buckets, "weekly", q.Windows.Weekly)

	resp := fetchResponse{
		Subscription: &subscription{Plan: "go", TierName: "Command Code Go"},
		Summary: []metric{
			{Key: "credits_available", Label: "Credits available", Value: round4(q.Credits.Available), Unit: "credits", Format: "number"},
		},
		Groups: []group{{DisplayName: "Go plan limits", Buckets: buckets}},
	}
	if q.Period.Requests > 0 || q.Period.TokensIn > 0 {
		resp.Summary = append(resp.Summary,
			metric{Key: "period_requests", Label: "Requests this period", Value: float64(q.Period.Requests), Format: "number"},
			metric{Key: "period_tokens", Label: "Tokens this period", Value: float64(q.Period.TokensIn + q.Period.TokensOut), Format: "number"},
			metric{Key: "period_cost", Label: "Market cost this period", Value: round6(q.Period.UsdCost), Unit: "USD", Format: "currency", Currency: "USD"},
		)
	}
	return okEnvelope(resp)
}

func appendBucket(out *[]bucket, window string, w *quotaWindow) {
	if w == nil || w.Cap <= 0 {
		return
	}
	*out = append(*out, bucket{
		Window:            window,
		RemainingFraction: fraction(w.Used, w.Cap),
		ResetTime:         w.ResetsAt,
		Description:       "spend " + fx(w.Used) + " of " + fx(w.Cap) + " credit cap",
	})
}

func getJSON[T any](url, key string) (*T, error) {
	httpReq, errNew := http.NewRequest(http.MethodGet, url, nil)
	if errNew != nil {
		return nil, errNew
	}
	httpReq.Header.Set("Accept", "application/json")
	if key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}

	clientHTTP := &http.Client{Timeout: 15 * time.Second}
	res, errDo := clientHTTP.Do(httpReq)
	if errDo != nil {
		return nil, errDo
	}
	defer func() { _, _ = io.Copy(io.Discard, res.Body); _ = res.Body.Close() }()

	body, errRead := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if errRead != nil {
		return nil, errRead
	}
	if res.StatusCode != http.StatusOK {
		return nil, &httpError{status: res.StatusCode, body: string(body)}
	}
	out := new(T)
	if errJSON := json.Unmarshal(body, out); errJSON != nil {
		return nil, errJSON
	}
	return out, nil
}

type httpError struct {
	status int
	body   string
}

func (e *httpError) Error() string {
	b := e.body
	if len(b) > 240 {
		b = b[:240]
	}
	return "HTTP " + itoa(e.status) + ": " + b
}

// fraction returns remaining/cap, clamped, so a fully-consumed window reads 0.
func fraction(used, cap float64) float64 {
	if cap <= 0 {
		return 1
	}
	f := (cap - used) / cap
	if f < 0 {
		return 0
	}
	if f > 1 {
		return 1
	}
	return round4(f)
}

func msToISO(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

func fx(v float64) string { return strings.TrimRight(strings.TrimRight(itoa6(v), "0"), ".") }

func itoa6(v float64) string {
	b, _ := json.Marshal(round6(v))
	return string(b)
}

func itoa(v int) string { b, _ := json.Marshal(v); return string(b) }

func round4(v float64) float64 { return float64(int64(v*10000+0.5)) / 10000 }

func round6(v float64) float64 { return float64(int64(v*1000000+0.5)) / 1000000 }

// ---- Envelope helpers -----------------------------------------------------

func okEnvelope(v any) ([]byte, error) {
	raw, errMarshal := json.Marshal(v)
	if errMarshal != nil {
		return nil, errMarshal
	}
	return json.Marshal(envelope{OK: true, Result: raw})
}

func errorEnvelope(code, message string) []byte {
	raw, _ := json.Marshal(envelope{OK: false, Error: &envelopeErr{Code: code, Message: message}})
	return raw
}

func writeResponse(response *C.cliproxy_buffer, raw []byte) {
	if response == nil || len(raw) == 0 {
		return
	}
	ptr := C.CBytes(raw)
	if ptr == nil {
		return
	}
	response.ptr = ptr
	response.len = C.size_t(len(raw))
}
