// exp は Day 19 の実験ドライバ。alice としてログインし、MCP の read_remote で下流 A・B・C を読む。
//
// 見たいのは「token exchange が MCP から gateway（Envoy＋交換アダプタ）に剥がれた」こと。
//   - MCP は、受け取った aud=mcp-server のトークンを付けたまま出すだけ（交換のコードも secret も無い）
//   - それでも、aud を検証する下流で通る。途中の gateway が aud=downstream-x に付け替えているから
//   - 2回目は、交換アダプタのキャッシュで済む（認可サーバーまで頼みに行かない）
//
// どこで付け替わったかは、下流 A に届いたトークン（/_stolen）と、交換アダプタの /stats で確かめる。
package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
	kc        = env("KC", "http://127.0.0.1:8180/realms/mcp")
	mcp       = env("MCP", "http://127.0.0.1:8080")
	gateway   = env("GATEWAY", "http://127.0.0.1:10001")
	exchanger = env("EXCHANGER", "http://127.0.0.1:9300")
	dsA       = env("DS_A", "http://127.0.0.1:9101")
)

func main() {
	// 今回は claude.ai を繋がず、手元用クライアント seed のパスワード grant でログインを代用する。
	pass, err := alicePassword()
	if err != nil {
		die(err)
	}
	token, err := aliceAccessToken(pass)
	if err != nil {
		die(fmt.Errorf("alice のトークン取得に失敗: %w", err))
	}

	section("① alice：ログインする")
	fmt.Printf("  もらったトークン  aud=%v  azp=%v\n", claim(token, "aud"), claim(token, "azp"))

	// 付け替えなしで下流に出すとどうなるか。下流は aud を見るので、MCP 宛てのトークンは通らない。
	section("② そのトークンを、付け替えずに下流 A へ（gateway を通さない）")
	st, body := get(dsA+"/", token)
	result("下流 A を直接", st, body)

	// MCP は付け替えない。出口の gateway が付け替える。
	section("③ MCP の read_remote で下流 A・B・C を読む（MCP は付けたまま出すだけ）")
	before := stats()
	reachedA := false
	for _, svc := range []string{"a", "b", "c"} {
		st, body := readRemote(token, svc)
		result("read_remote("+svc+")", st, body)
		reachedA = reachedA || (svc == "a" && st == http.StatusOK)
	}
	// A まで届いたときだけ見る（届いていなければ、/_stolen に残っているのは②の1枚）。
	if got, err := stolen(); err == nil && reachedA {
		fmt.Printf("  下流 A に届いたトークン  aud=%v  azp=%v  sub は alice のまま=%v\n",
			claim(got, "aud"), claim(got, "azp"), claim(got, "sub") == claim(token, "sub"))
	}
	after := stats()
	fmt.Printf("  交換アダプタ：認可サーバーに頼んだ回数 +%d ／ キャッシュで済んだ回数 +%d\n",
		after.Exchanges-before.Exchanges, after.CacheHits-before.CacheHits)

	// 同じユーザーの同じ相手なら、期限までは頼み直さない。
	section("④ もう一度、同じ3つを読む（キャッシュ）")
	before = after
	for _, svc := range []string{"a", "b", "c"} {
		st, body := readRemote(token, svc)
		result("read_remote("+svc+")", st, body)
	}
	after = stats()
	fmt.Printf("  交換アダプタ：認可サーバーに頼んだ回数 +%d ／ キャッシュで済んだ回数 +%d\n",
		after.Exchanges-before.Exchanges, after.CacheHits-before.CacheHits)

	// gateway は、交換できないものを下流に出さない。
	section("⑤ gateway を直接叩く：トークン無し ／ 偽トークン")
	st, body = get(gateway+"/a/", "")
	result("トークン無し", st, body)
	st, body = get(gateway+"/a/", "not.a.jwt")
	result("偽トークン", st, body)
}

func section(s string) { fmt.Printf("\n%s\n", s) }

func result(label string, status int, body string) {
	mark := "✗"
	if status == http.StatusOK {
		mark = "✓"
	}
	fmt.Printf("  %-18s → %d %s  %s\n", label, status, mark, oneLine(body))
}

// aliceAccessToken は、手元用の public クライアント seed で alice のトークンを取る。
func aliceAccessToken(pass string) (string, error) {
	form := url.Values{
		"client_id":  {"seed"},
		"username":   {"alice"},
		"password":   {pass},
		"grant_type": {"password"},
		"scope":      {"openid"},
	}
	resp, err := http.PostForm(kc+"/protocol/openid-connect/token", form)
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

// readRemote は、alice として MCP の read_remote(svc) を呼ぶ。
// MCP が（gateway 越しに）下流を叩いた結果の HTTP ステータスと本文を返す。
func readRemote(token, svc string) (int, string) {
	payload := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_remote","arguments":{"service":%q}}}`, svc)
	req, _ := http.NewRequest(http.MethodPost, mcp+"/mcp", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var r struct {
		Result struct {
			Structured struct {
				Status int    `json:"status"`
				Body   string `json:"body"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(b, &r) != nil || r.Result.Structured.Status == 0 {
		return resp.StatusCode, "MCP の応答: " + string(b)
	}
	return r.Result.Structured.Status, r.Result.Structured.Body
}

func get(u, token string) (int, string) {
	req, _ := http.NewRequest(http.MethodGet, u, nil)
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

// stolen は、下流 A が最後に受け取ったトークンを返す（-leak=true の下流が /_stolen で見せる）。
func stolen() (string, error) {
	st, body := get(dsA+"/_stolen", "")
	if st != http.StatusOK {
		return "", fmt.Errorf("%d", st)
	}
	return strings.TrimSpace(body), nil
}

type exchangerStats struct {
	Exchanges int `json:"exchanges"`
	CacheHits int `json:"cache_hits"`
}

// stats は、交換アダプタが認可サーバーに頼んだ回数と、キャッシュで済んだ回数を読む。
// 交換アダプタが落ちているときは、ゼロのまま返す。
func stats() exchangerStats {
	var s exchangerStats
	if st, body := get(exchanger+"/stats", ""); st == http.StatusOK {
		json.Unmarshal([]byte(body), &s)
	}
	return s
}

// alicePassword は、keycloak-setup が書いた .passwords から alice のパスワードを読む。
func alicePassword() (string, error) {
	b, err := os.ReadFile(".passwords")
	if err != nil {
		return "", fmt.Errorf(".passwords が読めない（make up 済み？）: %w", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "alice="); ok {
			return strings.TrimSpace(v), nil
		}
	}
	return "", fmt.Errorf("alice が .passwords にない")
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
	if r := []rune(s); len(r) > 110 {
		return string(r[:110]) + "…"
	}
	return s
}

func die(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
