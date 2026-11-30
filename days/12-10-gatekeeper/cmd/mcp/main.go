// mcp は Day 2 の最低限の MCP サーバー（Streamable HTTP、ステートレス）を、そのまま使い回したもの。
// 認可は入れていない。守りは手前の Cloudflare（WAF・Access）に任せる。
//
// MCP サーバー自身は何も確かめない。ただ、手前の守りを通ってきたリクエストに
// どの合言葉が付いていたか（値は出さず、有無と形だけ）をログに出す。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kou1046/advent2026-mcp-authz/days/12-10-gatekeeper/internal/notes"
)

const maxRequest = 1 << 20

type server struct {
	path    string
	origins map[string]bool
	store   notes.Store
	logger  *slog.Logger
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "listen address")
	path := flag.String("path", "/mcp", "path of the MCP endpoint")
	origins := flag.String("allowed-origins", "", "comma separated Origin values to accept (requests without Origin are always accepted)")
	flag.Parse()

	s := &server{
		path:    *path,
		origins: map[string]bool{},
		store:   notes.NewMemory(),
		logger:  slog.New(slog.NewJSONHandler(os.Stdout, nil)),
	}
	for _, o := range strings.Split(*origins, ",") {
		if o = strings.TrimSpace(o); o != "" {
			s.origins[o] = true
		}
	}

	s.logger.Info("listening", "addr", *addr, "path", *path)
	if err := http.ListenAndServe(*addr, s); err != nil {
		s.logger.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

// logEntry はリクエストごとに1行出すログの中身。
type logEntry struct {
	era       string
	rpcMethod string
	rpcID     string
	tool      string
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var le logEntry
	status := s.serve(w, r, &le)

	s.logger.Info("request",
		"client_ip", clientIP(r),
		"method", r.Method,
		"path", r.URL.Path,
		"origin", r.Header.Get("Origin"),
		"user_agent", r.UserAgent(),
		"protocol_version", r.Header.Get("MCP-Protocol-Version"),
		"x_api_key", describeSecret(r.Header.Get("X-Api-Key")),
		"authorization", describeAuthorization(r.Header.Get("Authorization")),
		"access_jwt", r.Header.Get("Cf-Access-Jwt-Assertion") != "",
		"era", le.era,
		"rpc_method", le.rpcMethod,
		"rpc_id", le.rpcID,
		"tool", le.tool,
		"status", status,
		"duration_ms", time.Since(start).Milliseconds(),
	)
}

func (s *server) serve(w http.ResponseWriter, r *http.Request, le *logEntry) int {
	if r.URL.Path != s.path {
		http.NotFound(w, r)
		return http.StatusNotFound
	}
	// ブラウザ経由の DNS リバインディング対策。Origin が付いていて知らない値なら断る。
	if o := r.Header.Get("Origin"); o != "" && !s.origins[o] {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return http.StatusForbidden
	}
	// ステートレスなので、サーバーから話しかける GET のストリームも、セッションを消す DELETE も持たない。
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return http.StatusMethodNotAllowed
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequest))
	if err != nil {
		return writeError(w, nil, &rpcError{status: http.StatusBadRequest, Code: codeParseError, Message: "cannot read body"})
	}
	req, rerr := parseRequest(body)
	if rerr != nil {
		return writeError(w, nil, rerr)
	}
	le.rpcMethod = req.Method
	le.rpcID = string(req.ID)
	le.tool = req.params.Name

	// 通知には返事をしない。
	if req.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return http.StatusAccepted
	}

	var result map[string]any
	if req.params.protocolVersion() != "" {
		le.era = "modern"
		result, rerr = s.handleModern(r, req)
	} else {
		le.era = "legacy"
		result, rerr = s.handleLegacy(r, req)
	}
	if rerr != nil {
		return writeError(w, req.ID, rerr)
	}
	return writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
}

func clientIP(r *http.Request) string {
	if ip := r.Header.Get("CF-Connecting-IP"); ip != "" {
		return ip
	}
	return r.RemoteAddr
}

// describeSecret は合言葉の値を出さずに、付いていたかと長さだけを返す。
func describeSecret(v string) string {
	if v == "" {
		return "なし"
	}
	return fmt.Sprintf("あり（%d 文字）", len(v))
}

// describeAuthorization は Authorization の形だけを返す。
// Access のサービストークンを1本で送ると JSON になり、OAuth なら Bearer になる。
// ただし Access 越しでは届かない（Access がエッジで受け取って消し、代わりに Cf-Access-Jwt-Assertion を付ける）。
// JSON が見えるのは、Access を通さずに手元から直接叩いたときだけ。
func describeAuthorization(v string) string {
	switch {
	case v == "":
		return "なし"
	case strings.HasPrefix(v, "Bearer "):
		return "Bearer"
	case strings.HasPrefix(strings.TrimSpace(v), "{"):
		return "JSON（サービストークン？）"
	}
	return describeSecret(v)
}

func writeJSON(w http.ResponseWriter, status int, v any) int {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
	return status
}

func writeError(w http.ResponseWriter, id json.RawMessage, e *rpcError) int {
	status := e.status
	if status == 0 {
		status = http.StatusOK
	}
	return writeJSON(w, status, map[string]any{"jsonrpc": "2.0", "id": id, "error": e})
}
