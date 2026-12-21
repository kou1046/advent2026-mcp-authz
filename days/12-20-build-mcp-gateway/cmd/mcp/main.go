// Command mcp は、Day 20 の最小 MCP サーバー（A・B 共通のバイナリ。env で出し分ける）。
//
// MCP_AUD=mcp-a / mcp-b … 自分の宛先（aud）。届いたトークンの aud がこれでなければ 401。
// MCP_NAME=A / B        … tools/call の結果に入れる自分の名前。
//
// トランスポートは JSON-RPC over HTTP POST の同期（ラボは SSE/セッションを簡略化）。
// ツールは read_note を1つだけ。結果に「自分が受け取ったトークンの aud と sub」を入れて返す
// ＝ gateway（集約サーバー）が backend ごとに aud を付け替えたことを、呼び手が目で確かめられる。
package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"

	"github.com/kou1046/advent2026-mcp-authz/days/12-20-build-mcp-gateway/internal/jwtverify"
)

const maxRequest = 1 << 20

type server struct {
	name     string // A / B
	aud      string // mcp-a / mcp-b（自分の宛先）
	verifier *jwtverify.Verifier
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  struct {
		Name string `json:"name"`
	} `json:"params"`
}

func main() {
	addr := env("ADDR", ":9500")
	issuer := env("ISS", "http://issuer:9000")
	metadata := env("ISS_METADATA", issuer+"/.well-known/openid-configuration")
	aud := env("MCP_AUD", "mcp-a")
	name := env("MCP_NAME", "A")

	s := &server{name: name, aud: aud, verifier: jwtverify.New(issuer, metadata)}
	http.HandleFunc("/mcp", s.serve)
	log.Printf("mcp-%s: listening %s (aud=%s iss=%s) — 最小 MCP。read_note を1つ持つ", name, addr, aud, issuer)
	log.Fatal(http.ListenAndServe(addr, nil))
}

func (s *server) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// 届いたトークンを確かめる。aud が自分（MCP_AUD）でなければ 401。
	// ＝ gateway が付け替えそこねた（宛先違いの）トークンは、ここで弾かれる。
	token := bearer(r.Header.Get("Authorization"))
	claims, err := s.verifier.Verify(token, s.aud)
	if err != nil {
		log.Printf("mcp-%s: 401 token rejected: %v (got aud=%v)", s.name, err, claims["aud"])
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		http.Error(w, "invalid_token: "+err.Error(), http.StatusUnauthorized)
		return
	}
	sub, _ := claims["sub"].(string)

	body, _ := io.ReadAll(io.LimitReader(r.Body, maxRequest))
	var req rpcRequest
	if json.Unmarshal(body, &req) != nil || req.JSONRPC != "2.0" {
		writeError(w, nil, -32700, "parse error")
		return
	}
	log.Printf("mcp-%s: %s (aud=%s sub=%s)", s.name, req.Method, s.aud, sub)

	switch req.Method {
	case "initialize":
		writeResult(w, req.ID, map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "mcp-" + s.name, "version": "0.1.0"},
		})
	case "tools/list":
		writeResult(w, req.ID, map[string]any{"tools": []map[string]any{{
			"name":        "read_note",
			"description": "server " + s.name + " のメモを1件読む。",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		}}})
	case "tools/call":
		if req.Params.Name != "read_note" {
			writeError(w, req.ID, -32602, "unknown tool: "+req.Params.Name)
			return
		}
		// 自分が受け取ったトークンの宛先（aud）と、持ち主（sub）を結果に入れて返す。
		payload := map[string]any{"server": s.name, "aud": s.aud, "sub": sub}
		b, _ := json.Marshal(payload)
		writeResult(w, req.ID, map[string]any{
			"content":           []map[string]any{{"type": "text", "text": string(b)}},
			"structuredContent": payload,
			"isError":           false,
		})
	default:
		writeError(w, req.ID, -32601, "method not found: "+req.Method)
	}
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

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
