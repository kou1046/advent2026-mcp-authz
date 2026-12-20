// Package jwtverify は、届いたアクセストークン（JWT）を確かめる。
// MCP サーバーと下流 API で同じ検証を使い回すために、ここに切り出した。
// 確かめるのは、署名・iss・exp と、任意で aud の4つ。
//
// 公開鍵は、認可サーバーのメタデータの jwks_uri から取ってきて、kid ごとにキャッシュする。
// 知らない kid のトークンが来たら、鍵が入れ替わったとみなして取り直す（ただし、間を空ける）。
package jwtverify

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

type Verifier struct {
	issuer   string // 信じる認可サーバー（iss と突き合わせる）
	metadata string // 認可サーバーのメタデータの URL（コンテナの中から読む）
	client   *http.Client

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
}

// refetchInterval は、知らない kid が来ても、これより短い間隔では JWKS を取り直さない。
const refetchInterval = 30 * time.Second

func New(issuer, metadata string) *Verifier {
	return &Verifier{
		issuer:   issuer,
		metadata: metadata,
		client:   &http.Client{Timeout: 5 * time.Second},
		keys:     map[string]*rsa.PublicKey{},
	}
}

// Verify は、トークンを確かめて、中身（クレーム）を返す。
// audience が空文字なら aud は確かめない（下流で「aud を見ない」丸腰モードを作るため）。
// ダメなときは、error_description にそのまま書ける理由を返す。
func (v *Verifier) Verify(token, audience string) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("not a JWT")
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := decodePart(parts[0], &header); err != nil {
		return nil, errors.New("malformed header")
	}

	// 1. 署名。alg はトークンを送ってきた側が書いた値なので、信じずに RS256 だけを受け付ける。
	if header.Alg != "RS256" {
		return nil, fmt.Errorf("alg %q is not accepted", header.Alg)
	}
	key, err := v.key(header.Kid)
	if err != nil {
		return nil, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, errors.New("malformed signature")
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig) != nil {
		return nil, errors.New("bad signature")
	}

	// ここから先は、署名が正しいので、中身を信じて読める。
	var claims map[string]any
	if err := decodePart(parts[1], &claims); err != nil {
		return nil, errors.New("malformed payload")
	}

	// 2. iss。自分が信じる認可サーバーが出したか。
	if iss, _ := claims["iss"].(string); iss != v.issuer {
		return claims, fmt.Errorf("iss %q is not trusted", iss)
	}

	// 3. aud。自分宛てか。audience が空なら確かめない（丸腰モード）。
	if audience != "" && !HasAudience(claims["aud"], audience) {
		return claims, fmt.Errorf("aud does not include %s", audience)
	}

	// 4. exp。期限が切れていないか。
	exp, ok := claims["exp"].(float64)
	if !ok {
		return claims, errors.New("no exp")
	}
	if time.Now().After(time.Unix(int64(exp), 0)) {
		return claims, errors.New("token expired")
	}
	return claims, nil
}

func HasAudience(aud any, want string) bool {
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

// key は、kid に合う公開鍵を返す。手元になければ JWKS を取り直す。
func (v *Verifier) key(kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if k, ok := v.keys[kid]; ok {
		return k, nil
	}
	if time.Since(v.fetchedAt) < refetchInterval {
		return nil, fmt.Errorf("unknown kid %q", kid)
	}
	keys, err := v.fetchKeys()
	v.fetchedAt = time.Now()
	if err != nil {
		return nil, fmt.Errorf("cannot fetch JWKS: %v", err)
	}
	v.keys = keys
	if k, ok := v.keys[kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("unknown kid %q", kid)
}

// fetchKeys は、メタデータで jwks_uri を知り、JWKS から署名用の RSA 鍵を取り出す。
func (v *Verifier) fetchKeys() (map[string]*rsa.PublicKey, error) {
	var meta struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	if err := v.getJSON(v.metadata, &meta); err != nil {
		return nil, err
	}
	if meta.Issuer != v.issuer {
		return nil, fmt.Errorf("metadata issuer %q is not %q", meta.Issuer, v.issuer)
	}

	var jwks struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			Use string `json:"use"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := v.getJSON(meta.JWKSURI, &jwks); err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range jwks.Keys {
		if k.Kty != "RSA" || (k.Use != "" && k.Use != "sig") {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	return keys, nil
}

func (v *Verifier) getJSON(url string, out any) error {
	resp, err := v.client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func decodePart(s string, out any) error {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}
