// Command pdp は、Envoy の ext_authz から呼ばれる最小の PEP/PDP。
//
// Envoy は jwt_authn で検証した sub を x-mcp-user に起こし、MCP の JSON-RPC body と一緒にここへ渡す。
// ここは body を覗いて tools/call の params.name（例 a__read_note）を見て、通す(200)/弾く(403) を返す。
//   - initialize・tools/list → allow（ツール実行ではない）
//   - tools/call             → デフォルト allow。ただしデモ用に「b__read_note は bob には deny」を1つ入れる
//
// 2xx 以外はすべて拒否。body が読めない・identity が無いも fail-closed で 403。
package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
)

// jsonrpcPeek は、認可に要るところだけを body から抜く最小の形。
type jsonrpcPeek struct {
	Method string `json:"method"`
	Params struct {
		Name string `json:"name"`
	} `json:"params"`
}

func main() {
	addr := env("ADDR", ":9200")
	http.HandleFunc("/ext_authz", extAuthz)
	http.HandleFunc("/ext_authz/", extAuthz)
	log.Printf("pdp: listening %s — Envoy ext_authz を受け、tool 名を見て allow/deny", addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}

func extAuthz(w http.ResponseWriter, r *http.Request) {
	// 誰からのリクエストか。jwt_authn が検証済みトークンの sub から起こしたヘッダー。
	// これが無い＝検証を通っていない＝通さない（fail-closed）。
	user := r.Header.Get("X-Mcp-User")
	if user == "" {
		deny(w, user, "", "no identity (x-mcp-user)")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		deny(w, user, "", "cannot read body")
		return
	}
	var peek jsonrpcPeek
	if json.Unmarshal(body, &peek) != nil {
		deny(w, user, "", "unparsable body")
		return
	}

	// tools/call 以外（initialize / tools/list）は、有効なトークンさえあれば通す。
	if peek.Method != "tools/call" {
		allow(w, user, peek.Method, "not a tool call")
		return
	}

	tool := peek.Params.Name

	// デモ用のルール：b__read_note は bob には通さない（403 を見せるため）。
	if tool == "b__read_note" && user == "bob" {
		deny(w, user, tool, "policy: bob cannot call b__read_note")
		return
	}

	// それ以外はデフォルト allow。
	allow(w, user, tool, "default allow")
}

// allow は 200。Envoy は集約サーバーへ流す。
func allow(w http.ResponseWriter, user, tool, reason string) {
	log.Printf("ext_authz user=%s tool=%s -> ALLOW (%s)", user, tool, reason)
	w.Header().Set("X-Ext-Authz", "allow: "+reason)
	w.WriteHeader(http.StatusOK)
}

// deny は 403。Envoy はここで弾く（集約サーバーに届かない）。
func deny(w http.ResponseWriter, user, tool, reason string) {
	log.Printf("ext_authz user=%s tool=%s -> DENY (%s)", user, tool, reason)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "forbidden", "reason": reason})
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
