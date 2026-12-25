// Command aggregator は、MCP gateway の「集約サーバー」（今回の肝）。
//
// claude.ai のような MCP クライアントからは、これが1台の MCP サーバーに見える。
// 実際には裏で2台（A・B）を束ねている。前段の Envoy が検証(jwt_authn)と PEP(ext_authz) を済ませ、
// 通ったリクエストだけがここ（POST /mcp）に届く。
//
//   - initialize → A・B に initialize して、capabilities をマージして返す。
//   - tools/list → A・B の tools を集め、各 tool 名に a__ / b__ を付けて1つのリストにして返す。
//   - tools/call → params.name の接頭辞で backend を決め、接頭辞を剥がす。ユーザーのトークン
//     （Authorization: Bearer、aud=gateway）を Cognito の token exchange（RFC 8693）で
//     aud=mcp-a / mcp-b に交換し、その新トークンを載せて backend の /mcp に転送する。
//     交換は (sub, backend) でキャッシュ。
//
// Day 20 からの差し替えは doExchange：issuer の自作 /exchange ではなく、Cognito の
// /oauth2/token に grant_type=token-exchange で POST する（HTTP Basic は aggregator の client）。
//
// トランスポートは JSON-RPC over HTTP POST の同期（ラボは SSE/セッションを簡略化）。
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/kou1046/advent2026-mcp-authz/days/12-23-deploy-mcp-gateway/internal/obs"
)

const maxBody = 1 << 20

type backend struct {
	name   string // a / b
	prefix string // a__ / b__
	url    string // http://mcp-a:9500/mcp
	aud    string // mcp-a
}

type aggregator struct {
	backends []*backend // 順序を保つ（A→B）
	byName   map[string]*backend

	// Cognito token exchange の接続情報。
	tokenURL     string // https://<domain>.auth.<region>.amazoncognito.com/oauth2/token
	clientID     string // aggregator の client id
	clientSecret string // aggregator の client secret（SSM 由来）

	client *http.Client
	logger *slog.Logger

	mu    sync.Mutex
	cache map[cacheKey]cacheEntry
}

// cacheKey は「誰のトークンを」「どの backend 宛てに」交換したか。
type cacheKey struct {
	sub     string
	backend string
}
type cacheEntry struct {
	token   string
	expires time.Time
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  struct {
		Name string `json:"name"`
	} `json:"params"`
	raw map[string]json.RawMessage
}

func main() {
	ctx := context.Background()
	addr := env("ADDR", ":9400")
	tokenURL := env("COGNITO_TOKEN_URL", "")
	clientID := env("COGNITO_CLIENT_ID", "")
	clientSecret := env("COGNITO_CLIENT_SECRET", "")
	// backend 定義："name,url,aud" を ; で並べる。
	backendsSpec := env("BACKENDS", "a,http://mcp-a:9500/mcp,mcp-a;b,http://mcp-b:9500/mcp,mcp-b")

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	// OTel（OTLP/HTTP → コレクター）。失敗しても起動は続ける。
	shutdown, err := obs.Setup(ctx, env("OTEL_SERVICE_NAME", "aggregator"))
	if err != nil {
		logger.Warn("otel setup failed; continuing without traces", "err", err)
	} else {
		defer func() { _ = shutdown(context.Background()) }()
	}

	agg := &aggregator{
		byName:       map[string]*backend{},
		tokenURL:     tokenURL,
		clientID:     clientID,
		clientSecret: clientSecret,
		client:       &http.Client{Timeout: 5 * time.Second},
		logger:       logger,
		cache:        map[cacheKey]cacheEntry{},
	}
	for _, spec := range strings.Split(backendsSpec, ";") {
		if spec = strings.TrimSpace(spec); spec == "" {
			continue
		}
		p := strings.Split(spec, ",")
		if len(p) != 3 {
			fmt.Fprintf(os.Stderr, "bad backend spec: %s\n", spec)
			os.Exit(2)
		}
		b := &backend{name: p[0], prefix: p[0] + "__", url: p[1], aud: p[2]}
		agg.backends = append(agg.backends, b)
		agg.byName[b.name] = b
	}

	http.HandleFunc("/mcp", agg.serve)
	agg.logger.Info("aggregator listening", "addr", addr, "tokenURL", tokenURL, "backends", backendsSpec)
	if err := http.ListenAndServe(addr, nil); err != nil {
		agg.logger.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

func (a *aggregator) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// Envoy が付けた traceparent を継ぐ。以降の span（exchange / backend 転送）はこの続きになる。
	ctx := obs.Extract(r)
	userToken := bearer(r.Header.Get("Authorization"))
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxBody))

	var req rpcRequest
	if json.Unmarshal(body, &req) != nil || req.JSONRPC != "2.0" {
		writeError(w, nil, -32700, "parse error")
		return
	}
	_ = json.Unmarshal(body, &req.raw)

	switch req.Method {
	case "initialize":
		a.handleInitialize(ctx, w, &req, userToken)
	case "tools/list":
		a.handleToolsList(ctx, w, &req, userToken)
	case "tools/call":
		a.handleToolsCall(ctx, w, &req, userToken)
	default:
		writeError(w, req.ID, -32601, "method not found: "+req.Method)
	}
}

// handleInitialize は、A・B に initialize して capabilities をマージする。
func (a *aggregator) handleInitialize(ctx context.Context, w http.ResponseWriter, req *rpcRequest, userToken string) {
	caps := map[string]any{}
	for _, b := range a.backends {
		// discovery（initialize / tools/list）のトークンは使い捨て。キャッシュしない（tools/call のぶんだけ貯める）。
		token, _, err := a.tokenFor(ctx, userToken, b, false)
		if err != nil {
			writeError(w, req.ID, -32000, "exchange failed for "+b.name+": "+err.Error())
			return
		}
		res, err := a.forward(ctx, b, req.raw, token)
		if err != nil {
			writeError(w, req.ID, -32000, "backend "+b.name+" initialize failed: "+err.Error())
			return
		}
		if c, ok := res["capabilities"].(map[string]any); ok {
			for k, v := range c {
				caps[k] = v // どちらかが持つ capability を全部そのまま載せる（最小マージ）。
			}
		}
	}
	a.logger.Info("initialize merged", "backends", len(a.backends))
	writeResult(w, req.ID, map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    caps,
		"serverInfo":      map[string]any{"name": "mcp-gateway", "version": "0.1.0"},
	})
}

// handleToolsList は、A・B の tools を集め、各 tool 名に a__ / b__ を付けて1つにまとめる。
func (a *aggregator) handleToolsList(ctx context.Context, w http.ResponseWriter, req *rpcRequest, userToken string) {
	var merged []map[string]any
	for _, b := range a.backends {
		token, _, err := a.tokenFor(ctx, userToken, b, false)
		if err != nil {
			writeError(w, req.ID, -32000, "exchange failed for "+b.name+": "+err.Error())
			return
		}
		res, err := a.forward(ctx, b, req.raw, token)
		if err != nil {
			writeError(w, req.ID, -32000, "backend "+b.name+" tools/list failed: "+err.Error())
			return
		}
		tools, _ := res["tools"].([]any)
		for _, t := range tools {
			tm, ok := t.(map[string]any)
			if !ok {
				continue
			}
			name, _ := tm["name"].(string)
			tm["name"] = b.prefix + name // ここで名前空間を分ける：a__read_note / b__read_note
			merged = append(merged, tm)
		}
	}
	names := make([]string, 0, len(merged))
	for _, t := range merged {
		names = append(names, t["name"].(string))
	}
	a.logger.Info("tools/list merged", "count", len(merged), "names", names)
	writeResult(w, req.ID, map[string]any{"tools": merged})
}

// handleToolsCall は、接頭辞で backend を決めて剥がし、トークンを backend 宛てに交換して転送する。
func (a *aggregator) handleToolsCall(ctx context.Context, w http.ResponseWriter, req *rpcRequest, userToken string) {
	ctx, span := obs.Tracer().Start(ctx, "tools/call")
	defer span.End()

	name := req.Params.Name
	b := a.backendForTool(name)
	if b == nil {
		writeError(w, req.ID, -32602, "no backend for tool: "+name)
		return
	}
	bare := strings.TrimPrefix(name, b.prefix) // a__read_note -> read_note
	span.SetAttributes(
		attribute.String("mcp.backend", b.name),
		attribute.String("mcp.tool", name),
	)

	// 接頭辞を剥がした name で、転送用の body を組み直す。
	fwd := cloneRaw(req.raw)
	if p, ok := decodeParams(fwd["params"]); ok {
		p["name"] = bare
		fwd["params"], _ = marshalRaw(p)
	}

	// ユーザーのトークン（aud=gateway）を、この backend 宛て（aud=mcp-a / mcp-b）に交換する。
	// tools/call のトークンだけ (sub, backend) でキャッシュする。
	token, cached, err := a.tokenFor(ctx, userToken, b, true)
	if err != nil {
		writeError(w, req.ID, -32000, "exchange failed for "+b.name+": "+err.Error())
		return
	}
	a.logger.Info("tools/call exchange",
		"tool", name, "backend", b.name,
		"from_aud", claim(userToken, "aud"), "to_aud", claim(token, "aud"),
		"sub", claim(userToken, "sub"), "cached", cached)

	res, err := a.forward(ctx, b, fwd, token)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		writeError(w, req.ID, -32000, "backend "+b.name+" tools/call failed: "+err.Error())
		return
	}
	a.logger.Info("tools/call forwarded", "backend", b.name, "tool", bare, "status", http.StatusOK)
	writeResult(w, req.ID, res)
}

func (a *aggregator) backendForTool(name string) *backend {
	for _, b := range a.backends {
		if strings.HasPrefix(name, b.prefix) {
			return b
		}
	}
	return nil
}

// tokenFor は、userToken（aud=gateway）を backend 宛てに交換したトークンを返す。
// useCache が true なら、同じ (sub, backend) を期限まで Cognito に頼み直さず、結果を貯める。
// false（discovery）なら、キャッシュを読まず・書かず、毎回その場で交換する。
func (a *aggregator) tokenFor(ctx context.Context, userToken string, b *backend, useCache bool) (token string, cached bool, err error) {
	sub, _ := claim(userToken, "sub").(string)
	key := cacheKey{sub: sub, backend: b.name}
	now := time.Now()

	if useCache {
		a.mu.Lock()
		if e, ok := a.cache[key]; ok && now.Before(e.expires) {
			a.mu.Unlock()
			return e.token, true, nil
		}
		a.mu.Unlock()
	}

	tok, expiresIn, err := a.doExchange(ctx, userToken, b.aud)
	if err != nil {
		return "", false, err
	}
	if useCache {
		a.mu.Lock()
		a.cache[key] = cacheEntry{token: tok, expires: now.Add(expiresIn).Add(-10 * time.Second)}
		a.mu.Unlock()
	}
	return tok, false, nil
}

// doExchange は、Cognito の /oauth2/token に token-exchange（RFC 8693）で POST し、
// aud を付け替えたトークンをもらう。subject_token にユーザーのトークンを載せ、
// audience に backend の aud（mcp-a / mcp-b）を指定する。client 認証は HTTP Basic。
func (a *aggregator) doExchange(ctx context.Context, userToken, targetAud string) (string, time.Duration, error) {
	ctx, span := obs.Tracer().Start(ctx, "token exchange")
	defer span.End()
	span.SetAttributes(
		attribute.String("oauth.before_aud", str(claim(userToken, "aud"))),
		attribute.String("oauth.after_aud", targetAud),
	)

	form := url.Values{}
	form.Set("grant_type", "urn:ietf:params:oauth:grant-type:token-exchange")
	form.Set("subject_token", userToken)
	form.Set("subject_token_type", "urn:ietf:params:oauth:token-type:access_token")
	form.Set("requested_token_type", "urn:ietf:params:oauth:token-type:access_token")
	// Cognito の token exchange はダウンスコープ専用。要求する scope は
	//   (1) subject token が持っていて、かつ (2) audience の resource server に属する
	// 必要がある。aud=mcp-a の token を得るには scope=mcp-a/invoke を要求する。
	// subject 側の mcp-a/invoke・mcp-b/invoke は pre-token-gen Lambda が仕込んでいる。
	form.Set("audience", targetAud)
	form.Set("scope", targetAud+"/invoke")

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return "", 0, err
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.SetBasicAuth(a.clientID, a.clientSecret)

	resp, err := a.client.Do(httpReq)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return "", 0, err
	}
	defer resp.Body.Close()
	bdy, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if resp.StatusCode != http.StatusOK {
		span.SetStatus(codes.Error, resp.Status)
		return "", 0, fmt.Errorf("exchange %s: %s", resp.Status, strings.TrimSpace(string(bdy)))
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if json.Unmarshal(bdy, &out) != nil || out.AccessToken == "" {
		span.SetStatus(codes.Error, "no access_token")
		return "", 0, fmt.Errorf("no access_token in exchange response")
	}
	span.SetAttributes(attribute.Bool("oauth.cache_hit", false))
	return out.AccessToken, time.Duration(out.ExpiresIn) * time.Second, nil
}

// forward は、backend の /mcp に JSON-RPC を転送し、result を返す。
func (a *aggregator) forward(ctx context.Context, b *backend, raw map[string]json.RawMessage, token string) (map[string]any, error) {
	body, _ := json.Marshal(raw)
	httpReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, b.url, bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+token)
	// backend（mcp-a / mcp-b）へ trace 文脈を渡す。向こうが Extract して続きになる。
	obs.Inject(ctx, httpReq)
	resp, err := a.client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	bdy, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(bdy)))
	}
	var out struct {
		Result map[string]any  `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if json.Unmarshal(bdy, &out) != nil {
		return nil, fmt.Errorf("bad backend response")
	}
	if out.Error != nil {
		return nil, fmt.Errorf("backend error: %s", string(out.Error))
	}
	return out.Result, nil
}

func cloneRaw(m map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func decodeParams(raw json.RawMessage) (map[string]any, bool) {
	if len(raw) == 0 {
		return map[string]any{}, true
	}
	var p map[string]any
	if json.Unmarshal(raw, &p) != nil {
		return nil, false
	}
	return p, true
}

func marshalRaw(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	return json.RawMessage(b), err
}

func writeResult(w http.ResponseWriter, id json.RawMessage, result any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func writeError(w http.ResponseWriter, id json.RawMessage, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
}

func bearer(authz string) string {
	if len(authz) >= 7 && (authz[:7] == "Bearer " || authz[:7] == "bearer ") {
		return authz[7:]
	}
	return ""
}

// claim は、ログとキャッシュのために、JWT のペイロードを署名を確かめずに読む。
// 署名は Cognito（issuer）と MCP の検証が確かめている。
func claim(token, key string) any {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var all map[string]any
	if json.Unmarshal(b, &all) != nil {
		return nil
	}
	return all[key]
}

// str は、span 属性用に claim の値（any）を string に均す。
func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
