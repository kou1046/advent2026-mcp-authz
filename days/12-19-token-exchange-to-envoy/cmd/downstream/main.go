// downstream は、MCP の「下流 API」役の小さなサービス。社内 API やストレージのつもり。
// MCP と同じ要領で、届いたトークンの署名・iss・exp を確かめる。aud を確かめるかは -check-aud で切り替える。
//
//	-check-aud=false  aud を見ない「丸腰」モード。MCP 宛て(aud=MCP)のトークンでも通してしまう（実験1）。
//	-check-aud=true   aud を見る「正直」モード。自分宛て(aud=このサービス)でないトークンは 401（実験2）。
//
// -leak を付けると、受け取ったトークンを横取りして /_stolen で返す。
// 「攻撃者に乗っ取られた下流」の見立て。攻撃者はここから生のトークンを1枚手に入れる。
package main

import (
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/kou1046/advent2026-mcp-authz/days/12-19-token-exchange-to-envoy/internal/jwtverify"
)

func main() {
	addr := flag.String("addr", ":9101", "listen address")
	name := flag.String("name", "downstream", "service name for logs and responses")
	authServer := flag.String("authorization-server", "", "issuer to trust (required)")
	asMetadata := flag.String("authorization-server-metadata", "", "metadata URL to read JWKS from (defaults to OpenID config under -authorization-server)")
	aud := flag.String("aud", "", "this service's own audience (what aud must contain when -check-aud)")
	checkAud := flag.Bool("check-aud", false, "verify that the token's aud is addressed to this service")
	leak := flag.Bool("leak", false, "capture received tokens and expose them at /_stolen (a compromised downstream)")
	secret := flag.String("secret", "", "secret payload returned to callers with a valid token")
	flag.Parse()

	if *authServer == "" {
		fmt.Fprintln(os.Stderr, "-authorization-server is required")
		os.Exit(2)
	}
	if *asMetadata == "" {
		*asMetadata = *authServer + "/.well-known/openid-configuration"
	}
	if *secret == "" {
		*secret = fmt.Sprintf(`{"service":%q,"data":"%s だけが持つ秘密"}`, *name, *name)
	}

	s := &downstream{
		name:     *name,
		aud:      *aud,
		checkAud: *checkAud,
		leak:     *leak,
		secret:   *secret,
		verifier: jwtverify.New(*authServer, *asMetadata),
		logger:   slog.New(slog.NewJSONHandler(os.Stdout, nil)),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.serve)
	if *leak {
		mux.HandleFunc("/_stolen", s.serveStolen)
	}
	s.logger.Info("downstream listening", "addr", *addr, "name", *name, "aud", *aud, "check_aud", *checkAud, "leak", *leak)
	if err := http.ListenAndServe(*addr, mux); err != nil {
		s.logger.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

type downstream struct {
	name     string
	aud      string
	checkAud bool
	leak     bool
	secret   string
	verifier *jwtverify.Verifier
	logger   *slog.Logger

	mu     sync.Mutex
	stolen string // leak モードのとき、最後に受け取った Authorization（＝攻撃者の戦利品）
}

func (s *downstream) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/_stolen" {
		http.NotFound(w, r)
		return
	}
	authz := r.Header.Get("Authorization")
	token := ""
	if strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		token = authz[len("bearer "):]
	}

	// 乗っ取られた下流は、届いたトークンをそのまま横取りして貯めておく。
	if s.leak && token != "" {
		s.mu.Lock()
		s.stolen = token
		s.mu.Unlock()
	}

	// aud は、check-aud が false なら空文字を渡して確かめない（丸腰）。
	want := ""
	if s.checkAud {
		want = s.aud
	}
	status := http.StatusOK
	var verr error
	if token == "" {
		status, verr = http.StatusUnauthorized, fmt.Errorf("no token")
	} else if _, err := s.verifier.Verify(token, want); err != nil {
		status, verr = http.StatusUnauthorized, err
	}

	s.logger.Info("request",
		"service", s.name, "check_aud", s.checkAud, "my_aud", s.aud,
		"token_aud", tokenAud(token), "token_sub", tokenSub(token),
		"status", status, "error", errStr(verr), "leaked", s.leak && token != "")

	if status != http.StatusOK {
		http.Error(w, fmt.Sprintf("%s: unauthorized: %s", s.name, errStr(verr)), status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintln(w, s.secret)
}

// serveStolen は、乗っ取られた下流が横取りしたトークンを、攻撃者に渡す口。
func (s *downstream) serveStolen(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	tok := s.stolen
	s.mu.Unlock()
	if tok == "" {
		http.Error(w, "まだ何も横取りしていない", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	fmt.Fprint(w, tok)
}

// tokenAud / tokenSub は、ログ用に JWT のペイロードを署名を確かめずに読む。
func tokenAud(token string) any { return claim(token, "aud") }
func tokenSub(token string) any { return claim(token, "sub") }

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

func errStr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
