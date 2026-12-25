// Command mcp は、Day 23 の最小 MCP サーバー（A・B 共通のバイナリ。env で出し分ける）。
//
// MCP_KIND=notes / tasks … 何屋さんか。notes は list_notes/read_note、tasks は list_tasks/add_task。
// MCP_AUD=mcp-a / mcp-b   … 自分の宛先（aud）。届いたトークンの aud がこれでなければ 401。
// MCP_NAME=A / B          … tools/call の結果に入れる自分の名前。
// ISS                     … 信じる issuer（Cognito）。トークンの検証に使う。
//
// データはオンメモリ（notes / tasks をメモリに持つ。永続化しない）。tasks は add_task で増える。
// 各 tool の結果に「自分が受け取ったトークンの aud と sub」を添える
// ＝ gateway（集約サーバー）が backend ごとに aud を付け替えたことを、呼び手が目で確かめられる。
//
// トランスポートは JSON-RPC over HTTP POST の同期（ラボは SSE/セッションを簡略化）。
package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"sync"

	"go.opentelemetry.io/otel/attribute"

	"github.com/kou1046/advent2026-mcp-authz/days/12-23-deploy-mcp-gateway/internal/jwtverify"
	"github.com/kou1046/advent2026-mcp-authz/days/12-23-deploy-mcp-gateway/internal/obs"
)

const maxRequest = 1 << 20

type note struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Body  string `json:"body"`
}

type task struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Done  bool   `json:"done"`
}

type server struct {
	name     string // A / B
	kind     string // notes / tasks
	aud      string // mcp-a / mcp-b（自分の宛先）
	verifier *jwtverify.Verifier

	mu    sync.Mutex
	notes []note
	tasks []task
	seq   int // add_task の id 採番
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	} `json:"params"`
}

func main() {
	ctx := context.Background()
	addr := env("ADDR", ":9500")
	issuer := env("ISS", "http://issuer:9000")
	metadata := env("ISS_METADATA", issuer+"/.well-known/openid-configuration")
	aud := env("MCP_AUD", "mcp-a")
	name := env("MCP_NAME", "A")
	kind := env("MCP_KIND", "notes")

	// OTel（OTLP/HTTP → コレクター）。失敗しても起動は続ける。
	shutdown, err := obs.Setup(ctx, env("OTEL_SERVICE_NAME", "mcp-"+name))
	if err != nil {
		log.Printf("mcp-%s: otel setup failed; continuing without traces: %v", name, err)
	} else {
		defer func() { _ = shutdown(context.Background()) }()
	}

	s := &server{
		name:     name,
		kind:     kind,
		aud:      aud,
		verifier: jwtverify.New(issuer, metadata),
	}
	s.seed() // デモ用の初期データを積む。

	http.HandleFunc("/mcp", s.serve)
	log.Printf("mcp-%s: listening %s (kind=%s aud=%s iss=%s)", name, addr, kind, aud, issuer)
	log.Fatal(http.ListenAndServe(addr, nil))
}

// seed は、notes / tasks の初期データ（オンメモリ）を積む。
func (s *server) seed() {
	switch s.kind {
	case "notes":
		s.notes = []note{
			{ID: "n1", Title: "買い物", Body: "牛乳と卵"},
			{ID: "n2", Title: "読書メモ", Body: "Zanzibar を読む"},
		}
	case "tasks":
		s.tasks = []task{
			{ID: "t1", Title: "請求書を送る", Done: false},
			{ID: "t2", Title: "PR をレビュー", Done: true},
		}
		s.seq = 2
	}
}

func (s *server) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// 届いたトークンを確かめる。aud が自分（MCP_AUD）でなければ 401。
	// ＝ gateway が付け替えそこねた（宛先違いの）トークンは、ここで弾かれる。
	// 集約サーバーが付けた traceparent を継ぐ。これで verify / tools/call が同じトレースに乗る。
	ctx, span := obs.Tracer().Start(obs.Extract(r), "verify")
	token := bearer(r.Header.Get("Authorization"))
	claims, err := s.verifier.Verify(token, s.aud)
	if err != nil {
		span.SetAttributes(attribute.String("mcp.aud", s.aud))
		span.End()
		log.Printf("mcp-%s: 401 token rejected: %v (got aud=%v)", s.name, err, claims["aud"])
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		http.Error(w, "invalid_token: "+err.Error(), http.StatusUnauthorized)
		return
	}
	sub, _ := claims["sub"].(string)
	span.SetAttributes(attribute.String("mcp.aud", s.aud), attribute.String("mcp.sub", sub))
	span.End()

	body, _ := io.ReadAll(io.LimitReader(r.Body, maxRequest))
	var req rpcRequest
	if json.Unmarshal(body, &req) != nil || req.JSONRPC != "2.0" {
		writeError(w, nil, -32700, "parse error")
		return
	}
	log.Printf("mcp-%s: %s (kind=%s aud=%s sub=%s)", s.name, req.Method, s.kind, s.aud, sub)

	switch req.Method {
	case "initialize":
		writeResult(w, req.ID, map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "mcp-" + s.name, "version": "0.1.0"},
		})
	case "tools/list":
		writeResult(w, req.ID, map[string]any{"tools": s.toolList()})
	case "tools/call":
		s.handleToolsCall(ctx, w, &req, sub)
	default:
		writeError(w, req.ID, -32601, "method not found: "+req.Method)
	}
}

// toolList は、kind ごとの tool 定義を返す。
func (s *server) toolList() []map[string]any {
	emptyObj := map[string]any{"type": "object", "properties": map[string]any{}}
	switch s.kind {
	case "notes":
		return []map[string]any{
			{"name": "list_notes", "description": "メモの一覧を返す。", "inputSchema": emptyObj},
			{"name": "read_note", "description": "メモを1件読む（引数 id）。", "inputSchema": map[string]any{
				"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}},
			}},
		}
	case "tasks":
		return []map[string]any{
			{"name": "list_tasks", "description": "タスクの一覧を返す。", "inputSchema": emptyObj},
			{"name": "add_task", "description": "タスクを追加する（引数 title）。", "inputSchema": map[string]any{
				"type": "object", "properties": map[string]any{"title": map[string]any{"type": "string"}}, "required": []string{"title"},
			}},
		}
	}
	return nil
}

// handleToolsCall は、kind と tool 名で処理を振り分ける。結果に aud / sub を添える。
func (s *server) handleToolsCall(ctx context.Context, w http.ResponseWriter, req *rpcRequest, sub string) {
	_, span := obs.Tracer().Start(ctx, "tools/call")
	defer span.End()
	span.SetAttributes(attribute.String("mcp.tool", req.Params.Name))

	var data any
	switch {
	case s.kind == "notes" && req.Params.Name == "list_notes":
		s.mu.Lock()
		data = append([]note(nil), s.notes...)
		s.mu.Unlock()
	case s.kind == "notes" && req.Params.Name == "read_note":
		id, _ := req.Params.Arguments["id"].(string)
		s.mu.Lock()
		for _, n := range s.notes {
			if id == "" || n.ID == id {
				data = n
				break
			}
		}
		s.mu.Unlock()
		if data == nil {
			writeError(w, req.ID, -32602, "note not found: "+id)
			return
		}
	case s.kind == "tasks" && req.Params.Name == "list_tasks":
		s.mu.Lock()
		data = append([]task(nil), s.tasks...)
		s.mu.Unlock()
	case s.kind == "tasks" && req.Params.Name == "add_task":
		title, _ := req.Params.Arguments["title"].(string)
		if title == "" {
			writeError(w, req.ID, -32602, "add_task requires title")
			return
		}
		s.mu.Lock()
		s.seq++
		t := task{ID: taskID(s.seq), Title: title, Done: false}
		s.tasks = append(s.tasks, t)
		s.mu.Unlock()
		data = t
	default:
		writeError(w, req.ID, -32602, "unknown tool: "+req.Params.Name)
		return
	}

	// 自分が受け取ったトークンの宛先（aud）と、持ち主（sub）を結果に添える。
	payload := map[string]any{"server": s.name, "aud": s.aud, "sub": sub, "data": data}
	b, _ := json.Marshal(payload)
	writeResult(w, req.ID, map[string]any{
		"content":           []map[string]any{{"type": "text", "text": string(b)}},
		"structuredContent": payload,
		"isError":           false,
	})
}

func taskID(n int) string {
	return "t" + strconv.Itoa(n)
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
