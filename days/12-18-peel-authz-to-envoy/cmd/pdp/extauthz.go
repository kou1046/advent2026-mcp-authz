package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"time"
)

// ext_authz アダプタ。
//
// Envoy の ext_authz（HTTP モード＋with_request_body）が、リクエストを通す前にここへ問い合わせる。
// Envoy は「元の MCP リクエスト（JSON-RPC の body）」と、jwt_authn が claim から起こしたヘッダー
// x-mcp-user を一緒に送ってくる。ここで body を見てツール単位の認可を判定し、
//   - 通してよい → 200（Envoy はアプリへ流す）
//   - ダメ       → 403（Envoy が弾く。アプリには届かない）
// を返す。2xx 以外はすべて拒否なので、判定不能も fail-closed で 403。
//
// AuthZEN ネイティブではないので、ここが「ext_authz の呼び出し → OpenFGA Check」の変換アダプタ。
// 既存の AuthZEN エンドポイント（/access/v1/...）はそのまま残す（MCP の一覧検索が使う）。

// toolAction は MCP のツール名 → AuthZEN の action 名。Envoy からは body の method/params で届く。
var toolAction = map[string]string{
	"read_note":   "can_read",
	"write_note":  "can_write",
	"delete_note": "can_delete",
	"share_note":  "can_share",
}

// jsonrpcPeek は、認可に要るところだけを body から抜く最小の形。
type jsonrpcPeek struct {
	Method string `json:"method"`
	Params struct {
		Name      string `json:"name"`
		Arguments struct {
			ID string `json:"id"`
		} `json:"arguments"`
	} `json:"params"`
}

// ExtAuthz は Envoy ext_authz の問い合わせを受ける。パスは /ext_authz/...（path_prefix）。
func (s *server) ExtAuthz(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// 誰からのリクエストか。jwt_authn が検証済みトークンの sub から起こしたヘッダー。
	// これが無い＝検証を通っていない＝通さない（fail-closed）。
	user := r.Header.Get("X-Mcp-User")
	if user == "" {
		deny(w, "no identity (x-mcp-user)")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		deny(w, "cannot read body")
		return
	}
	var peek jsonrpcPeek
	if err := json.Unmarshal(body, &peek); err != nil {
		// JSON-RPC として読めない。通さない。
		deny(w, "unparsable body")
		return
	}

	// tools/call 以外（initialize / tools/list / server/discover / ping）は、
	// 有効なトークンさえあれば通す（ツール実行ではないので resource 単位の判定は無い）。
	if peek.Method != "tools/call" {
		allow(w, "method="+peek.Method+" (not a tool call)")
		return
	}

	tool := peek.Params.Name
	action, ok := toolAction[tool]
	if !ok {
		deny(w, "unknown tool: "+tool) // 対応表に無いツールは通さない（fail-closed）
		return
	}
	id := peek.Params.Arguments.ID

	// 作成（write_note で id 無し）と 一覧（read_note で id 無し）は、対象リソースが決まらない。
	//   - 作成：誰でも作れる（owner になる）。
	//   - 一覧：返す id は MCP が Search で絞る（＝アプリ側に残る object 単位のフィルタ）。
	// どちらも「有効なトークンがあれば通す」。ここでは粗く通し、細かいところはアプリに任せる。
	if id == "" && (tool == "write_note" || tool == "read_note") {
		allow(w, tool+" (create/list: 粗く通す)")
		return
	}
	if id == "" {
		deny(w, tool+" requires id")
		return
	}

	// ここからが「ツール単位（object 単位）の判定」。既存の OpenFGA Check に流す。
	if err := s.ensureResolved(ctx); err != nil {
		log.Printf("ext_authz: openfga not ready: %v", err)
		deny(w, "openfga not ready")
		return
	}
	relation := relationFor[action]
	fgaUser := "user:" + user
	object := "note:" + id
	now := time.Now()
	ok2, err := s.fga.Check(ctx, fgaUser, relation, object, now)
	if err != nil {
		log.Printf("ext_authz: check error: %v", err)
		deny(w, "check failed")
		return
	}
	if !ok2 {
		log.Printf("ext_authz user=%s tool=%s action=%s(%s) object=%s -> DENY", fgaUser, tool, action, relation, object)
		deny(w, "forbidden")
		return
	}
	log.Printf("ext_authz user=%s tool=%s action=%s(%s) object=%s -> ALLOW", fgaUser, tool, action, relation, object)
	allow(w, tool+" "+object)
}

// allow は 200。Envoy はアプリへ流す。
func allow(w http.ResponseWriter, reason string) {
	w.Header().Set("X-Ext-Authz", "allow: "+reason)
	w.WriteHeader(http.StatusOK)
}

// deny は 403。Envoy はここで弾く（アプリに届かない）。
func deny(w http.ResponseWriter, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "forbidden", "reason": reason})
}
