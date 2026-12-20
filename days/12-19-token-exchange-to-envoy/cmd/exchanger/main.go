// exchanger は、Envoy（gateway）の ext_authz から呼ばれる「交換アダプタ」。
//
// Envoy 本体には RFC 8693（token exchange）のフィルターが無い。そこで ext_authz の
// 「認可サーバーが 200 で返したヘッダーを、元のリクエストに上書きできる」仕組みを借りる。
//
//	Envoy ──(元のリクエストのヘッダーとパス)──▶ exchanger
//	   1. Authorization から、届いたトークン（subject_token、aud=MCP）を取り出す
//	   2. パスから、相手（audience）を決める          /exchange/a/... → downstream-a
//	   3. ユーザー×相手のキャッシュを引く。無ければ Keycloak に RFC 8693 で頼む
//	   4. 200 と Authorization: Bearer <新しいトークン> を返す
//	Envoy ◀── 200 なら Authorization を差し替えて下流へ。それ以外なら、下流に出さずに断る
//
// 交換を頼むための client_id と secret、認可サーバーの場所、キャッシュ。
// 12/14 では MCP が持っていたものを、全部ここが持つ。
package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const maxResponse = 1 << 20

func main() {
	addr := flag.String("addr", ":9300", "listen address")
	prefix := flag.String("path-prefix", "/exchange", "path prefix Envoy's ext_authz puts in front of the original path")
	tokenEndpoint := flag.String("token-endpoint", "", "token endpoint of the authorization server (required)")
	clientID := flag.String("client-id", "", "this gateway's client_id at the AS (the token-exchange requester)")
	clientSecret := flag.String("client-secret", "", "this gateway's client secret")
	audTemplate := flag.String("audience", "downstream-%s", "Sprintf template that turns the first path segment into an audience")
	services := flag.String("services", "a,b,c", "comma list of first path segments this gateway routes")
	noCache := flag.Bool("no-cache", false, "exchange on every request (to see what the cache saves)")
	flag.Parse()

	if *tokenEndpoint == "" || *clientID == "" {
		fmt.Fprintln(os.Stderr, "-token-endpoint and -client-id are required")
		os.Exit(2)
	}

	x := &exchanger{
		prefix:        *prefix,
		tokenEndpoint: *tokenEndpoint,
		clientID:      *clientID,
		clientSecret:  *clientSecret,
		audTemplate:   *audTemplate,
		services:      map[string]bool{},
		noCache:       *noCache,
		cache:         map[cacheKey]cacheEntry{},
		logger:        slog.New(slog.NewJSONHandler(os.Stdout, nil)),
	}
	for _, s := range strings.Split(*services, ",") {
		if s = strings.TrimSpace(s); s != "" {
			x.services[s] = true
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc(*prefix+"/", x.serve)
	mux.HandleFunc("/stats", x.serveStats)
	x.logger.Info("exchanger listening", "addr", *addr, "token_endpoint", *tokenEndpoint, "client_id", *clientID, "no_cache", *noCache)
	if err := http.ListenAndServe(*addr, mux); err != nil {
		x.logger.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

type exchanger struct {
	prefix        string
	tokenEndpoint string
	clientID      string
	clientSecret  string
	audTemplate   string
	services      map[string]bool
	noCache       bool
	logger        *slog.Logger

	mu        sync.Mutex
	cache     map[cacheKey]cacheEntry
	exchanges int // 認可サーバーまで頼みに行った回数
	hits      int // キャッシュで済んだ回数
}

// cacheKey は「誰のトークンを」「どこ宛てに」取り替えたか。
// トークンそのものは持たず、ハッシュで引く。
type cacheKey struct {
	subject  [sha256.Size]byte
	audience string
}

type cacheEntry struct {
	token   string
	expires time.Time
}

// serve は、Envoy の ext_authz からの問い合わせに答える。
// 200 なら「通してよい。Authorization はこれに差し替えて」、それ以外なら「通すな」。
func (x *exchanger) serve(w http.ResponseWriter, r *http.Request) {
	subject, ok := bearer(r.Header.Get("Authorization"))
	if !ok {
		x.deny(w, r, http.StatusUnauthorized, "", "no bearer token")
		return
	}
	aud, ok := x.audienceFor(r.URL.Path)
	if !ok {
		x.deny(w, r, http.StatusForbidden, "", "unknown destination")
		return
	}

	token, cached, err := x.tokenFor(subject, aud)
	if err != nil {
		x.deny(w, r, http.StatusForbidden, aud, err.Error())
		return
	}
	x.logger.Info("exchange", "path", r.URL.Path, "sub", claim(subject, "sub"),
		"from_aud", claim(subject, "aud"), "to_aud", claim(token, "aud"), "cached", cached, "status", http.StatusOK)

	// Envoy の allowed_upstream_headers に authorization を入れてあるので、これが元のリクエストに上書きされる。
	w.Header().Set("Authorization", "Bearer "+token)
	w.WriteHeader(http.StatusOK)
}

func (x *exchanger) deny(w http.ResponseWriter, r *http.Request, status int, aud, reason string) {
	x.logger.Info("exchange", "path", r.URL.Path, "to_aud", aud, "status", status, "error", reason)
	http.Error(w, "gateway: token exchange refused: "+reason, status)
}

// audienceFor は、パスの最初の区切りから相手を決める。 /exchange/a/... → downstream-a
// どのパスがどの下流に行くかは Envoy の route が決めている。ここの対応は、それと揃えておく。
func (x *exchanger) audienceFor(path string) (string, bool) {
	rest := strings.TrimPrefix(strings.TrimPrefix(path, x.prefix), "/")
	svc, _, _ := strings.Cut(rest, "/")
	if !x.services[svc] {
		return "", false
	}
	return fmt.Sprintf(x.audTemplate, svc), true
}

// tokenFor は、subject のトークンを aud 宛てに取り替えたものを返す。
// 同じユーザーの同じ相手なら、期限までは認可サーバーに頼み直さない。
func (x *exchanger) tokenFor(subject, aud string) (token string, cached bool, err error) {
	key := cacheKey{sha256.Sum256([]byte(subject)), aud}
	now := time.Now()

	if !x.noCache {
		x.mu.Lock()
		e, ok := x.cache[key]
		if ok && now.Before(e.expires) {
			x.hits++
			x.mu.Unlock()
			return e.token, true, nil
		}
		x.mu.Unlock()
	}

	token, expiresIn, err := x.exchange(subject, aud)
	x.mu.Lock()
	defer x.mu.Unlock()
	x.exchanges++
	if err != nil {
		return "", false, err
	}
	// 新しいトークンの期限まで持つ。ただし、元のトークンの期限は越えない
	// （元が切れたあとも、キャッシュの1枚で通り続けるのを避ける）。少し手前で切る。
	expires := now.Add(expiresIn)
	if exp, ok := claim(subject, "exp").(float64); ok {
		if t := time.Unix(int64(exp), 0); t.Before(expires) {
			expires = t
		}
	}
	x.cache[key] = cacheEntry{token: token, expires: expires.Add(-10 * time.Second)}
	return token, false, nil
}

// exchange は、認可サーバーの token endpoint に RFC 8693 の token exchange を頼む。
// 要求側は gateway 自身（confidential client）。secret で名乗る。
func (x *exchanger) exchange(subject, audience string) (string, time.Duration, error) {
	form := url.Values{
		"grant_type":           {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"subject_token":        {subject},
		"subject_token_type":   {"urn:ietf:params:oauth:token-type:access_token"},
		"requested_token_type": {"urn:ietf:params:oauth:token-type:access_token"},
		"audience":             {audience}, // aud を下流1枚に絞り込む
		"client_id":            {x.clientID},
		"client_secret":        {x.clientSecret},
	}
	resp, err := http.PostForm(x.tokenEndpoint, form)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("token endpoint %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if json.Unmarshal(b, &out) != nil || out.AccessToken == "" {
		return "", 0, fmt.Errorf("no access_token in exchange response")
	}
	return out.AccessToken, time.Duration(out.ExpiresIn) * time.Second, nil
}

// serveStats は、認可サーバーまで頼みに行った回数と、キャッシュで済んだ回数を返す（実験の観察用）。
func (x *exchanger) serveStats(w http.ResponseWriter, r *http.Request) {
	x.mu.Lock()
	defer x.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]int{"exchanges": x.exchanges, "cache_hits": x.hits, "cached_tokens": len(x.cache)})
}

func bearer(authz string) (string, bool) {
	if !strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		return "", false
	}
	return authz[len("bearer "):], true
}

// claim は、ログとキャッシュの期限のために、JWT のペイロードを署名を確かめずに読む。
// 署名は認可サーバーが交換のときに確かめている（確かめて通ったトークンだけがキャッシュに載る）。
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
