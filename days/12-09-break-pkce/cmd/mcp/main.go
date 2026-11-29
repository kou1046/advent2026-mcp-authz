// mcp は SDK を使わずに書いた、最低限の MCP サーバー（Streamable HTTP、ステートレス）。
// ツールは read_note と write_note の2つ。
//
// この連載の積み重ね：
//   12/3  トークンのないリクエストには 401 を返し、どこの認可サーバーに行けばいいかをメタデータ（RFC 9728）で教える。
//   12/5  届いたトークンの中身（iss、aud、sub など）をログに出す。
//   12/6  トークンの署名・iss・aud・exp を確かめ、ダメなら 401（error="invalid_token"）を返す。
//   12/7  メモを Postgres に置き、持ち主（トークンの iss と sub）で絞って、自分のメモだけ読み書きさせる。
//
// 12/9 は、ログインの流れ（redirect_uri / state / PKCE）を壊して試すのが主役なので、
// サーバーは 12/7 相当まで戻す。realm は1つ。テナントもマルチホストもない。
// MCP 仕様 2026-07-28（initialize なし、毎回 _meta でバージョンを送る）を主にしつつ、
// initialize から始める 2025-11-25 以前のクライアントにも応える。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kou1046/advent2026-mcp-authz/days/12-09-break-pkce/internal/notes"
)

const maxRequest = 1 << 20

// mcpPath は MCP のパス。
const mcpPath = "/mcp"

type server struct {
	issuer   string // 信じる認可サーバー（iss）。メタデータにも、これだけを書く
	resource string // このリソースの URL（aud に求める値。RFC 9728 のメタデータにも書く）
	verifier *verifier
	store    notes.Store
	logger   *slog.Logger
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "listen address")
	authServer := flag.String("authorization-server", "", "base URL of the authorization server (Keycloak) as seen from outside; the issuer is <base>/realms/<realm> (required)")
	authServerInternal := flag.String("authorization-server-internal", "", "base URL to read the authorization server's metadata from (defaults to -authorization-server)")
	realm := flag.String("realm", "memo", "Keycloak realm")
	resource := flag.String("resource", "", "canonical URL of this MCP server; access tokens must carry it in aud (required)")
	dbURL := flag.String("database-url", "", "Postgres connection string (required)")
	flag.Parse()

	if *authServer == "" {
		fmt.Fprintln(os.Stderr, "-authorization-server is required")
		os.Exit(2)
	}
	if *authServerInternal == "" {
		*authServerInternal = *authServer
	}
	if *resource == "" {
		fmt.Fprintln(os.Stderr, "-resource is required")
		os.Exit(2)
	}
	if *dbURL == "" {
		fmt.Fprintln(os.Stderr, "-database-url is required")
		os.Exit(2)
	}
	store, err := notes.NewPostgres(context.Background(), *dbURL)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot connect to the database:", err)
		os.Exit(1)
	}

	issuer := strings.TrimRight(*authServer, "/") + "/realms/" + *realm
	metadata := strings.TrimRight(*authServerInternal, "/") + "/realms/" + *realm + "/.well-known/openid-configuration"
	s := &server{
		issuer:   issuer,
		resource: *resource,
		verifier: newVerifier(issuer, metadata),
		store:    store,
		logger:   slog.New(slog.NewJSONHandler(os.Stdout, nil)),
	}

	s.logger.Info("listening", "addr", *addr, "issuer", issuer, "resource", *resource)
	if err := http.ListenAndServe(*addr, s); err != nil {
		s.logger.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

// logEntry はリクエストごとに1行出すログの中身。
type logEntry struct {
	era        string
	rpcMethod  string
	rpcID      string
	tool       string
	clientInfo json.RawMessage
	authError  string
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var le logEntry
	status := s.serve(w, r, &le)

	s.logger.Info("request",
		"client_ip", r.RemoteAddr,
		"method", r.Method,
		"path", r.URL.Path,
		"user_agent", r.UserAgent(),
		"protocol_version", r.Header.Get("MCP-Protocol-Version"),
		"era", le.era,
		"rpc_method", le.rpcMethod,
		"rpc_id", le.rpcID,
		"tool", le.tool,
		"client_info", le.clientInfo,
		"bearer", hasBearer(r),
		"token", tokenClaims(r),
		"auth_error", le.authError,
		"status", status,
		"duration_ms", time.Since(start).Milliseconds(),
	)
}

func (s *server) serve(w http.ResponseWriter, r *http.Request, le *logEntry) int {
	// メタデータは、/.well-known/oauth-protected-resource に MCP のパスを差し込んだ場所に置く。
	if r.URL.Path == metadataPrefix+mcpPath {
		return s.serveMetadata(w, r)
	}
	if r.URL.Path != mcpPath {
		http.NotFound(w, r)
		return http.StatusNotFound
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
	le.clientInfo = req.params.ClientInfo

	// 本文を読んでから断るのは、何を呼ぼうとして断られたのかをログに残すため。
	claims, err := s.authorize(r)
	if err != nil {
		if !errors.Is(err, errNoToken) {
			le.authError = err.Error()
		}
		return s.unauthorized(w, r, err)
	}
	// 検証を通ったトークンから、メモの持ち主（iss と sub）を取り出して、ツールに渡す。
	iss, _ := claims["iss"].(string)
	sub, _ := claims["sub"].(string)
	r = r.WithContext(withOwner(r.Context(), notes.Owner{Iss: iss, Sub: sub}))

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
