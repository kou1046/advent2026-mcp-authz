// Command issuer は、手元で完結する最小の JWT 発行所。
//
// 役割は2つだけ：
//   - RS256 の署名鍵を起動時に1つ作り、公開鍵を JWKS（/.well-known/jwks.json）で配る。
//     → Envoy の jwt_authn が remote_jwks でここを読み、署名を検証する。
//   - GET /token?sub=<名前> で、その人になりすませる JWT を1つ返す（実験用）。
//     → iss / aud / exp を固定値で付ける。Keycloak の代わりの軽量版。
//
// 本物の IdP ではない（ログインもパスワードも無い）。Day 18 の主役は「検証を Envoy に剥がす」
// ことなので、発行側はトークンを配れれば十分、という割り切り。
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
	"time"
)

func main() {
	addr := env("ADDR", ":9000")
	issuer := env("ISS", "http://issuer:9000")
	audience := env("AUD", "mcp-server")

	// 起動のたびに鍵を作る（手元用。作り直すと kid も変わる＝Envoy は JWKS を取り直す）。
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatal(err)
	}
	const kid = "dev-1"

	// JWKS：公開鍵を配る口。Envoy jwt_authn の remote_jwks がここを読む。
	http.HandleFunc("/.well-known/jwks.json", func(w http.ResponseWriter, r *http.Request) {
		pub := key.PublicKey
		jwk := map[string]any{
			"kty": "RSA",
			"use": "sig",
			"alg": "RS256",
			"kid": kid,
			"n":   b64(pub.N.Bytes()),
			"e":   b64(big.NewInt(int64(pub.E)).Bytes()),
		}
		writeJSON(w, map[string]any{"keys": []any{jwk}})
	})

	// GET /token?sub=alice … alice になりすませる JWT を1つ返す。
	// 署名・aud・iss・exp を Envoy が確かめる材料として付ける。sub がそのまま user:<名前> になる。
	http.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		sub := r.URL.Query().Get("sub")
		if sub == "" {
			http.Error(w, "sub is required", http.StatusBadRequest)
			return
		}
		aud := audience
		if a := r.URL.Query().Get("aud"); a != "" {
			aud = a // aud を違う値にして「宛先違い」を試すための抜け道
		}
		now := time.Now()
		tok, err := sign(key, kid, map[string]any{
			"iss": issuer,
			"sub": sub,
			"aud": aud,
			"iat": now.Unix(),
			"exp": now.Add(time.Hour).Unix(),
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"access_token": tok, "token_type": "Bearer"})
	})

	log.Printf("issuer: listening %s (iss=%s aud=%s kid=%s) — JWKS と /token を配る軽量発行所", addr, issuer, audience, kid)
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
