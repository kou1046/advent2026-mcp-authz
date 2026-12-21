// Command issuer は、手元で完結する最小の JWT 発行所（Day 18 の cmd/issuer を流用）。
//
// 役割は3つ：
//   - RS256 の署名鍵を起動時に1つ作り、公開鍵を JWKS（/.well-known/jwks.json）で配る。
//     → Envoy の jwt_authn と、MCP サーバー A・B の検証がここを読む。
//   - GET /token?sub=<名前> で、その人になりすませる JWT を1つ返す（aud=["gateway"], azp=seed）。
//   - GET /exchange?token=<jwt>&aud=<target> で、届いたトークンを確かめ、sub は据え置き・
//     aud=[target]・azp=gateway の新しい JWT を発行して返す（RFC 8693 token exchange の自作・簡略版）。
//
// 本物の IdP ではない（ログインもパスワードも無い）。発行側はトークンを配れれば十分、という割り切り。
package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log"
	"math/big"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	addr := env("ADDR", ":9000")
	issuer := env("ISS", "http://issuer:9000")

	// 起動のたびに鍵を作る（手元用。作り直すと kid も変わる＝検証側は JWKS を取り直す）。
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatal(err)
	}
	const kid = "dev-1"

	// JWKS：公開鍵を配る口。Envoy jwt_authn の remote_jwks と、MCP の検証がここを読む。
	http.HandleFunc("/.well-known/jwks.json", func(w http.ResponseWriter, r *http.Request) {
		pub := key.PublicKey
		writeJSON(w, map[string]any{"keys": []any{map[string]any{
			"kty": "RSA", "use": "sig", "alg": "RS256", "kid": kid,
			"n": b64(pub.N.Bytes()), "e": b64(big.NewInt(int64(pub.E)).Bytes()),
		}}})
	})

	// OIDC メタデータ。MCP の jwtverify が jwks_uri を知るために読む。
	http.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"issuer":   issuer,
			"jwks_uri": issuer + "/.well-known/jwks.json",
		})
	})

	// GET /token?sub=alice … alice になりすませる JWT を1つ返す。
	// aud=["gateway"]（ユーザートークンの宛先は gateway）、azp=seed（手元クライアント）。
	http.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		sub := r.URL.Query().Get("sub")
		if sub == "" {
			http.Error(w, "sub is required", http.StatusBadRequest)
			return
		}
		now := time.Now()
		tok, err := sign(key, kid, map[string]any{
			"iss": issuer,
			"sub": sub,
			"aud": []string{"gateway"},
			"azp": "seed",
			"iat": now.Unix(),
			"exp": now.Add(time.Hour).Unix(),
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"access_token": tok, "token_type": "Bearer"})
	})

	// GET /exchange?token=<jwt>&aud=<target> … token を確かめ、aud を付け替えた新トークンを返す。
	// RFC 8693 の token exchange を、この発行所が自分で受け持つ簡略版。要求側は gateway（集約サーバー）。
	// sub は据え置き、aud=[target]、azp=gateway。失敗は 4xx。
	http.HandleFunc("/exchange", func(w http.ResponseWriter, r *http.Request) {
		subjectToken := r.URL.Query().Get("token")
		target := r.URL.Query().Get("aud")
		if subjectToken == "" || target == "" {
			http.Error(w, "token and aud are required", http.StatusBadRequest)
			return
		}
		// 届いたトークン（subject_token）を自分の鍵で確かめる。aud=gateway でなければ交換しない。
		claims, err := verify(key, subjectToken)
		if err != nil {
			http.Error(w, "subject token invalid: "+err.Error(), http.StatusUnauthorized)
			return
		}
		if !hasAud(claims["aud"], "gateway") {
			http.Error(w, "subject token aud is not gateway", http.StatusForbidden)
			return
		}
		sub, _ := claims["sub"].(string)
		if sub == "" {
			http.Error(w, "subject token has no sub", http.StatusForbidden)
			return
		}
		now := time.Now()
		tok, err := sign(key, kid, map[string]any{
			"iss": issuer,
			"sub": sub,          // 誰のトークンか、は変えない
			"aud": []string{target}, // 宛先だけ付け替える
			"azp": "gateway",    // 交換を頼んだのは gateway（集約サーバー）
			"iat": now.Unix(),
			"exp": now.Add(30 * time.Minute).Unix(),
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"access_token": tok, "token_type": "Bearer", "expires_in": 1800})
	})

	log.Printf("issuer: listening %s (iss=%s kid=%s) — JWKS・/token・/exchange を配る軽量発行所", addr, issuer, kid)
	log.Fatal(http.ListenAndServe(addr, nil))
}

// sign は header.payload を RS256 で署名して JWT 文字列にする。
func sign(key *rsa.PrivateKey, kid string, claims map[string]any) (string, error) {
	header := map[string]any{"alg": "RS256", "typ": "JWT", "kid": kid}
	hb, _ := json.Marshal(header)
	cb, _ := json.Marshal(claims)
	signingInput := b64(hb) + "." + b64(cb)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return signingInput + "." + b64(sig), nil
}

// verify は自分の鍵で署名と exp を確かめ、クレームを返す（/exchange の subject_token 用）。
func verify(key *rsa.PrivateKey, token string) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errString("not a JWT")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, errString("malformed signature")
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], sig) != nil {
		return nil, errString("bad signature")
	}
	pb, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errString("malformed payload")
	}
	var claims map[string]any
	if json.Unmarshal(pb, &claims) != nil {
		return nil, errString("malformed payload")
	}
	if exp, ok := claims["exp"].(float64); !ok || time.Now().After(time.Unix(int64(exp), 0)) {
		return nil, errString("token expired")
	}
	return claims, nil
}

func hasAud(aud any, want string) bool {
	switch a := aud.(type) {
	case string:
		return a == want
	case []any:
		for _, x := range a {
			if s, _ := x.(string); s == want {
				return true
			}
		}
	}
	return false
}

type errString string

func (e errString) Error() string { return string(e) }

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
