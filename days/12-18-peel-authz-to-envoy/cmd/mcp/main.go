// mcp は SDK を使わずに書いた、最低限の MCP サーバー（Streamable HTTP、ステートレス）。
// ツールは read_note / write_note / delete_note / share_note の4つ。
//
// 認可（PEP）：ツールを実行する前に、まず PDP（AuthZEN）に「この操作、していい？」と聞く。
// 一覧は Search、点チェックは Evaluation。許可されたときだけ本処理へ進む（check-first）。
// 判断ロジックはこの中に無い。-pdp には PDP の discovery URL を渡す（ここを変えれば無改修で差し替え）。
//
// トークン検証（iss / aud / exp / 署名）は Day 6 のまま。今回は resource レベルの認可（ReBAC）で、
// 持ち主・共有先は OpenFGA のタプルが持つ（Day 7 の owner 絞り SQL は使わない）。
//
//	-break=no-initialize  古い版の initialize だけに「そんなメソッドはない」と返す
//	-break=no-discover    新しい版の server/discover だけに「そんなメソッドはない」と返す
//	-break=bad-version    サーバーが対応する版として、存在しない版を返す
//	-break=bad-schema     ツールの inputSchema を null にする
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kou1046/advent2026-mcp-authz/days/12-18-peel-authz-to-envoy/internal/authz"
	"github.com/kou1046/advent2026-mcp-authz/days/12-18-peel-authz-to-envoy/internal/fga"
	"github.com/kou1046/advent2026-mcp-authz/days/12-18-peel-authz-to-envoy/internal/notes"
)

const maxRequest = 1 << 20

type server struct {
	path    string
	origins map[string]bool
	brk     string
	store   notes.Store
	logger  *slog.Logger

	// Day 18：トークン検証も PEP（点チェック）も Envoy に剥がした。
	// 「誰からのリクエストか」は Envoy が jwt_authn で検証し、claim(sub) をこのヘッダーに載せて渡す。
	// アプリはそれを信じる（クライアントが同名ヘッダーを偽装しても、Envoy が上書き/除去する前提）。
	userHeader string

	// 一覧（read_note）だけは、返す id を Search で絞る＝object 単位のフィルタはアプリに残る。
	// その口として PDP（AuthZEN Resource Search → OpenFGA ListObjects）を引き続き使う。
	guard *authz.Guard
	// 関係のタプルを書く口（OpenFGA 直）。作成で owner、共有で viewer/editor を書く。
	fga *fga.Client
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "listen address")
	path := flag.String("path", "/mcp", "path of the MCP endpoint")
	origins := flag.String("allowed-origins", "", "comma separated Origin values to accept (requests without Origin are always accepted)")
	userHeader := flag.String("trusted-user-header", "X-Mcp-User", "header set by the trusted proxy (Envoy) that carries the verified subject")
	brk := flag.String("break", "", "break mode: no-initialize, no-discover, bad-version or bad-schema")
	pdp := flag.String("pdp", "", "PDP discovery URL (AuthZEN .well-known/authzen-configuration), used for list filtering (Resource Search). required")
	databaseURL := flag.String("database-url", "", "Postgres DSN for the note store (required)")
	fgaAPI := flag.String("fga", "", "OpenFGA HTTP API URL for writing relation tuples (required)")
	flag.Parse()

	switch *brk {
	case "", "no-initialize", "no-discover", "bad-version", "bad-schema":
	default:
		fmt.Fprintf(os.Stderr, "unknown break mode: %s\n", *brk)
		os.Exit(2)
	}
	if *pdp == "" {
		fmt.Fprintln(os.Stderr, "-pdp is required")
		os.Exit(2)
	}
	if *databaseURL == "" {
		fmt.Fprintln(os.Stderr, "-database-url is required")
		os.Exit(2)
	}
	if *fgaAPI == "" {
		fmt.Fprintln(os.Stderr, "-fga is required")
		os.Exit(2)
	}

	// メモ本体の保管は Postgres（id で引くだけ。関係は OpenFGA が持つ）。
	store, err := notes.NewPostgres(context.Background(), *databaseURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot connect to database: %v\n", err)
		os.Exit(1)
	}

	// OpenFGA（関係ストア）。起動時に store "notes" と authorization model を用意する。
	// PDP はこの store を遅延で引き当てるので、MCP が先に作っておく。openfga 起動直後は
	// まだ受け付けないことがあるので、少しリトライする。
	fgaClient, err := fga.New(*fgaAPI)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot create openfga client: %v\n", err)
		os.Exit(1)
	}
	if err := ensureFGA(fgaClient); err != nil {
		fmt.Fprintf(os.Stderr, "cannot bootstrap openfga store: %v\n", err)
		os.Exit(1)
	}

	// PDP への口（discovery の向き先だけ）。Day 18 では点チェック（PEP）は Envoy に移したので、
	// アプリが PDP を使うのは一覧（read_note の Search＝読める id を絞る）だけ。対応表も read 一本。
	pdpClient := authz.NewHTTPPDP(*pdp, "")
	guard := authz.NewGuard(pdpClient, map[authz.ToolName]authz.ActionName{
		authz.ToolReadNote: authz.CanRead,
	})

	s := &server{
		path:       *path,
		userHeader: *userHeader,
		origins:    map[string]bool{},
		brk:        *brk,
		store:      store,
		logger:     slog.New(slog.NewJSONHandler(os.Stdout, nil)),
		guard:      guard,
		fga:        fgaClient,
	}
	for _, o := range strings.Split(*origins, ",") {
		if o = strings.TrimSpace(o); o != "" {
			s.origins[o] = true
		}
	}

	s.logger.Info("listening", "addr", *addr, "path", *path, "trusted_user_header", *userHeader, "break", *brk, "pdp", *pdp)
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
		"client_ip", clientIP(r),
		"method", r.Method,
		"path", r.URL.Path,
		"origin", r.Header.Get("Origin"),
		"user_agent", r.UserAgent(),
		"protocol_version", r.Header.Get("MCP-Protocol-Version"),
		"era", le.era,
		"rpc_method", le.rpcMethod,
		"rpc_id", le.rpcID,
		"tool", le.tool,
		"client_info", le.clientInfo,
		"user", r.Header.Get(s.userHeader),
		"auth_error", le.authError,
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
	le.clientInfo = req.params.ClientInfo

	// Day 18：トークン検証も「通していいか」の点チェックも、手前の Envoy が済ませている。
	// アプリに届いた時点で「検証済み・認可済み」のはず。誰からのリクエストかは、Envoy が
	// jwt_authn の sub claim から起こしたヘッダーで渡してくる。アプリはそれを信じる。
	// ヘッダーが無い＝Envoy を通さず直叩きされた、とみて通さない（fail-closed）。
	user := r.Header.Get(s.userHeader)
	if user == "" {
		le.authError = "no " + s.userHeader + " (reached app without going through Envoy?)"
		http.Error(w, "missing trusted identity", http.StatusUnauthorized)
		return http.StatusUnauthorized
	}
	// subject は OpenFGA の user:<名前> になる（owner タプルを書く相手、一覧 Search の主語）。
	ctx := authz.WithSubject(r.Context(), authz.UserSubject(user))
	r = r.WithContext(ctx)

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

// ensureFGA は OpenFGA の store "notes" と model を用意する。openfga 起動直後は受け付けないことが
// あるので、少しのあいだリトライする。
func ensureFGA(c *fga.Client) error {
	ctx := context.Background()
	var err error
	for i := 0; i < 30; i++ {
		if err = c.EnsureStore(ctx); err == nil {
			return nil
		}
		time.Sleep(time.Second)
	}
	return err
}

func clientIP(r *http.Request) string {
	if ip := r.Header.Get("CF-Connecting-IP"); ip != "" {
		return ip
	}
	return r.RemoteAddr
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
