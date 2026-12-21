// exp は Day 20 の実験ドライバ。alice と bob でログインし、Envoy(:10000) 経由で MCP gateway を叩く。
//
// 見たいのは3つ：
//   - tools/list が A・B からマージされ、a__read_note / b__read_note の2つに見える（集約できた）
//   - tools/call が接頭辞で振り分けられ、backend ごとに aud が mcp-a / mcp-b に付け替わる（交換）
//   - 検証は Envoy（jwt_authn で 401）、PEP も Envoy（ext_authz→PDP で 403）、交換は集約サーバー
//
// 凡例：200=通過 / 401=Envoy 検証で拒否 / 403=Envoy PEP で拒否。
package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

var (
	issuer  = env("ISSUER", "http://127.0.0.1:9000")
	gateway = env("GATEWAY", "http://127.0.0.1:10000")
)

func main() {
	// ① alice ログイン
	section("① alice：ログインする（issuer /token）")
	aliceTok, err := login("alice")
	if err != nil {
		die(err)
	}
	fmt.Printf("  もらったトークン  aud=%v  azp=%v  sub=%v\n", claim(aliceTok, "aud"), claim(aliceTok, "azp"), claim(aliceTok, "sub"))

	// ② initialize（Envoy 経由）
	section("② initialize（Envoy 経由で集約サーバーへ）")
	st, res := rpc(aliceTok, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	result("initialize", st, summarize(res))

	// ③ tools/list（A・B がマージされて見える）
	section("③ tools/list（A・B がマージされて1つに見える）")
	st, res = rpc(aliceTok, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	result("tools/list", st, "tools="+toolNames(res))

	// ④ tools/call a__read_note → aud=mcp-a に付け替わる
	section("④ tools/call a__read_note（A へ振り分け。aud が mcp-a に付け替わる）")
	st, res = callTool(aliceTok, "a__read_note")
	result("a__read_note", st, "result="+toolPayload(res))

	// ⑤ tools/call b__read_note → aud=mcp-b
	section("⑤ tools/call b__read_note（B へ振り分け。aud が mcp-b に付け替わる）")
	st, res = callTool(aliceTok, "b__read_note")
	result("b__read_note", st, "result="+toolPayload(res))

	// ⑥ もう一度 ④⑤（集約サーバーのキャッシュが効く。ログに cached=true）
	section("⑥ もう一度 a__ / b__（集約サーバーのトークンキャッシュが効く：ログ cached=true）")
	st, res = callTool(aliceTok, "a__read_note")
	result("a__read_note (2)", st, "result="+toolPayload(res))
	st, res = callTool(aliceTok, "b__read_note")
	result("b__read_note (2)", st, "result="+toolPayload(res))

	// ⑦ トークン無し → Envoy jwt_authn で 401（集約サーバーまで届かない）
	section("⑦ トークン無しで叩く（Envoy jwt_authn が 401。集約サーバーまで届かない）")
	st, res = callTool("", "a__read_note")
	result("no token", st, oneLine(res))

	// ⑧ bob で b__read_note → Envoy ext_authz→PDP が 403（集約サーバーまで届かない）
	section("⑧ bob で b__read_note（Envoy ext_authz→PDP が 403。集約サーバーまで届かない）")
	bobTok, err := login("bob")
	if err != nil {
		die(err)
	}
	st, res = callTool(bobTok, "b__read_note")
	result("bob b__read_note", st, oneLine(res))
	// 参考：bob でも a__read_note は通る（ルールは b__read_note だけ）。
	st, res = callTool(bobTok, "a__read_note")
	result("bob a__read_note", st, "result="+toolPayload(res))
}

func section(s string) { fmt.Printf("\n%s\n", s) }

func result(label string, status int, detail string) {
	mark := "✗"
	switch status {
	case http.StatusOK:
		mark = "✓ 通過"
	case http.StatusUnauthorized:
		mark = "✗ 401 Envoy 検証で拒否"
	case http.StatusForbidden:
		mark = "✗ 403 Envoy PEP で拒否"
	}
	fmt.Printf("  %-18s → %d %s  %s\n", label, status, mark, detail)
}

// login は issuer /token?sub=<name> でトークンをもらう（claude.ai のログインの代わり）。
func login(sub string) (string, error) {
	resp, err := http.Get(issuer + "/token?sub=" + sub)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if json.Unmarshal(b, &out) != nil || out.AccessToken == "" {
		return "", fmt.Errorf("no access_token")
	}
	return out.AccessToken, nil
}

func callTool(token, name string) (int, string) {
	payload := fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":%q,"arguments":{}}}`, name)
	return rpc(token, payload)
}

// rpc は Envoy(:10000) 経由で /mcp に JSON-RPC を POST する。
func rpc(token, payload string) (int, string) {
	req, _ := http.NewRequest(http.MethodPost, gateway+"/mcp", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, string(b)
}

// toolNames は tools/list の応答から tool 名を取り出す。
func toolNames(res string) string {
	var r struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if json.Unmarshal([]byte(res), &r) != nil {
		return oneLine(res)
	}
	names := make([]string, 0, len(r.Result.Tools))
	for _, t := range r.Result.Tools {
		names = append(names, t.Name)
	}
	return "[" + strings.Join(names, " ") + "]"
}

// toolPayload は tools/call の structuredContent（{server,aud,sub}）を取り出す。
func toolPayload(res string) string {
	var r struct {
		Result struct {
			Structured json.RawMessage `json:"structuredContent"`
		} `json:"result"`
	}
	if json.Unmarshal([]byte(res), &r) != nil || len(r.Result.Structured) == 0 {
		return oneLine(res)
	}
	return oneLine(string(r.Result.Structured))
}

func summarize(res string) string {
	var r struct {
		Result struct {
			Capabilities map[string]any `json:"capabilities"`
			ServerInfo   map[string]any `json:"serverInfo"`
		} `json:"result"`
	}
	if json.Unmarshal([]byte(res), &r) != nil {
		return oneLine(res)
	}
	caps := make([]string, 0, len(r.Result.Capabilities))
	for k := range r.Result.Capabilities {
		caps = append(caps, k)
	}
	return fmt.Sprintf("serverInfo=%v capabilities=%v", r.Result.ServerInfo, caps)
}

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

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return s
}

func die(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
