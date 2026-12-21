// Command aggregator は、MCP gateway の「集約サーバー」（今回の肝）。
//
// claude.ai のような MCP クライアントからは、これが1台の MCP サーバーに見える。
// 実際には裏で2台（A・B）を束ねている。前段の Envoy が検証(jwt_authn)と PEP(ext_authz) を済ませ、
// 通ったリクエストだけがここ（POST /mcp）に届く。
//
//   - initialize → A・B に initialize して、capabilities をマージして返す。
//   - tools/list → A・B の tools を集め、各 tool 名に a__ / b__ を付けて1つのリストにして返す。
//   - tools/call → params.name の接頭辞で backend を決め、接頭辞を剥がす。ユーザーのトークン
//                  （Authorization: Bearer、aud=gateway）を issuer /exchange で aud=mcp-a / mcp-b に
//                  交換し、その新トークンを載せて backend の /mcp に転送する。交換は (sub, backend) でキャッシュ。
//
// トランスポートは JSON-RPC over HTTP POST の同期（ラボは SSE/セッションを簡略化）。
package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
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
	exchange string // issuer の /exchange
	client   *http.Client
	logger   *slog.Logger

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
	addr := flag.String("addr", ":9400", "listen address")
	exchange := flag.String("exchange-endpoint", "http://issuer:9000/exchange", "issuer token-exchange endpoint")
	// backend 定義："name,url,aud" を ; で並べる。
	backendsFlag := flag.String("backends", "a,http://mcp-a:9500/mcp,mcp-a;b,http://mcp-b:9500/mcp,mcp-b", "backends: name,url,aud separated by ;")
	flag.Parse()

	agg := &aggregator{
		byName:   map[string]*backend{},
		exchange: *exchange,
		client:   &http.Client{Timeout: 5 * time.Second},
		logger:   slog.New(slog.NewJSONHandler(os.Stdout, nil)),
		cache:    map[cacheKey]cacheEntry{},
	}
	for _, spec := range strings.Split(*backendsFlag, ";") {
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
	agg.logger.Info("aggregator listening", "addr", *addr, "exchange", *exchange, "backends", *backendsFlag)
	if err := http.ListenAndServe(*addr, nil); err != nil {
		agg.logger.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

func (a *aggregator) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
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
		a.handleInitialize(w, &req, userToken)
	case "tools/list":
		a.handleToolsList(w, &req, userToken)
	case "tools/call":
		a.handleToolsCall(w, &req, body, userToken)
	default:
		writeError(w, req.ID, -32601, "method not found: "+req.Method)
	}
}

// handleInitialize は、A・B に initialize して capabilities をマージする。
func (a *aggregator) handleInitialize(w http.ResponseWriter, req *rpcRequest, userToken string) {
	caps := map[string]any{}
	for _, b := range a.backends {
		// discovery（initialize / tools/list）のトークンは使い捨て。キャッシュしない（tools/call のぶんだけ貯める）。
		token, _, err := a.tokenFor(userToken, b, false)
		if err != nil {
			writeError(w, req.ID, -32000, "exchange failed for "+b.name+": "+err.Error())
			return
		}
		res, err := a.forward(b, req.raw, token)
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
func (a *aggregator) handleToolsList(w http.ResponseWriter, req *rpcRequest, userToken string) {
	var merged []map[string]any
	for _, b := range a.backends {
		token, _, err := a.tokenFor(userToken, b, false)
		if err != nil {
			writeError(w, req.ID, -32000, "exchange failed for "+b.name+": "+err.Error())
			return
		}
		res, err := a.forward(b, req.raw, token)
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
func (a *aggregator) handleToolsCall(w http.ResponseWriter, req *rpcRequest, body []byte, userToken string) {
	name := req.Params.Name
	b := a.backendForTool(name)
	if b == nil {
		writeError(w, req.ID, -32602, "no backend for tool: "+name)
		return
	}
	bare := strings.TrimPrefix(name, b.prefix) // a__read_note -> read_note

	// 接頭辞を剥がした name で、転送用の body を組み直す。
	fwd := cloneRaw(req.raw)
	if p, ok := decodeParams(fwd["params"]); ok {
		p["name"] = bare
		fwd["params"], _ = marshalRaw(p)
	}

	// ユーザーのトークン（aud=gateway）を、この backend 宛て（aud=mcp-a / mcp-b）に交換する。
	// tools/call のトークンだけ (sub, backend) でキャッシュする。
	token, cached, err := a.tokenFor(userToken, b, true)
	if err != nil {
		writeError(w, req.ID, -32000, "exchange failed for "+b.name+": "+err.Error())
		return
	}
	a.logger.Info("tools/call exchange",
		"tool", name, "backend", b.name,
		"from_aud", claim(userToken, "aud"), "to_aud", claim(token, "aud"),
		"sub", claim(userToken, "sub"), "cached", cached)

	res, err := a.forward(b, fwd, token)
	if err != nil {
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
// useCache が true なら、同じ (sub, backend) を期限まで issuer に頼み直さず、結果を貯める。
// false（discovery）なら、キャッシュを読まず・書かず、毎回その場で交換する。
func (a *aggregator) tokenFor(userToken string, b *backend, useCache bool) (token string, cached bool, err error) {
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

	tok, expiresIn, err := a.doExchange(userToken, b.aud)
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

// doExchange は、issuer の /exchange に GET して aud を付け替えたトークンをもらう（RFC 8693 の自作口）。
func (a *aggregator) doExchange(userToken, targetAud string) (string, time.Duration, error) {
	url := fmt.Sprintf("%s?token=%s&aud=%s", a.exchange, userToken, targetAud)
	resp, err := a.client.Get(url)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	bdy, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("exchange %s: %s", resp.Status, strings.TrimSpace(string(bdy)))
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if json.Unmarshal(bdy, &out) != nil || out.AccessToken == "" {
		return "", 0, fmt.Errorf("no access_token in exchange response")
	}
	return out.AccessToken, time.Duration(out.ExpiresIn) * time.Second, nil
}

// forward は、backend の /mcp に JSON-RPC を転送し、result を返す。
func (a *aggregator) forward(b *backend, raw map[string]json.RawMessage, token string) (map[string]any, error) {
	body, _ := json.Marshal(raw)
	httpReq, _ := http.NewRequest(http.MethodPost, b.url, bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+token)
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
// 署名は issuer が /exchange と MCP が検証で確かめている。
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
