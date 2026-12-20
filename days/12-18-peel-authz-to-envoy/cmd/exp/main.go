// exp は Day 18 の実験ドライバ。軽量 issuer からトークンをもらい、手前の Envoy を通して MCP を叩く。
//
// 見たいのは「認可がアプリから Envoy に剥がれた」こと。だから結果は MCP の中身だけでなく、
// 「どこで落ちたか」を HTTP ステータスで見る：
//   - 200 … 通った（Envoy の検証も判定も通過。アプリが応答）
//   - 401 … Envoy の jwt_authn（トークン検証）で弾かれた。アプリには届いていない
//   - 403 … Envoy の ext_authz →PDP（ツール単位の判定）で弾かれた。アプリには届いていない
//
// アプリ（MCP）はもう JWT 検証も点チェックもしない。Envoy が付けた x-mcp-user を信じるだけ。
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	issuer := env("ISSUER", "http://127.0.0.1:9000")
	envoy := env("ENVOY", "http://127.0.0.1:10000")

	alice := login(issuer, envoy, "alice")
	bob := login(issuer, envoy, "bob")
	anon := &client{base: envoy, token: ""}            // トークン無し
	forged := &client{base: envoy, token: "not.a.jwt"} // 偽トークン

	// 1. alice が自分のメモを作る（作成は誰でも＝owner になる）。
	section("① alice：メモを作る（owner になる）")
	r := alice.call("write_note", map[string]any{"title": "alice のメモ", "body": "ひみつ"})
	id := noteID(r.structured)
	step("write_note（作成）", r, "note="+id)
	if id == "" {
		die(fmt.Errorf("メモ作成に失敗: %s", r.line()))
	}

	// 2. alice が自分のメモを読む → 通る（200）。
	section("② alice：自分のメモを読む → 通る")
	step("read_note "+id, alice.call("read_note", map[string]any{"id": id}), "owner なので ✓")

	// 3. トークン無し → Envoy の jwt_authn で 401（アプリまで行かない）。
	section("③ トークン無し → Envoy jwt_authn が弾く")
	step("read_note "+id, anon.call("read_note", map[string]any{"id": id}), "検証はもうアプリに無い。手前の Envoy で落ちる")

	// 4. 偽トークン → これも jwt_authn で 401。
	section("④ 偽トークン → Envoy jwt_authn が弾く")
	step("read_note "+id, forged.call("read_note", map[string]any{"id": id}), "署名が合わない")

	// 5. bob が alice のメモを読む → Envoy の ext_authz→PDP で 403。
	section("⑤ bob：alice のメモを読む → Envoy ext_authz→PDP が弾く")
	step("read_note "+id, bob.call("read_note", map[string]any{"id": id}), "関係が無い（viewer でない）。body を見た PDP が deny")

	// 6. bob が alice のメモを書き換える → 403。
	section("⑥ bob：alice のメモを書き換える → 403")
	step("write_note "+id, bob.call("write_note", map[string]any{"id": id, "title": "乗っ取り", "body": "x"}), "editor でない")

	// 7. bob の一覧（共有前）→ 読める id は無い（空）。絞り込みは「その人が読めるものだけ」。
	section("⑦ bob：一覧（共有前）→ 読める id は無い")
	rb0 := bob.call("read_note", map[string]any{})
	step("read_note（一覧・bob）", rb0, "見れる="+listIDs(rb0.structured))

	// 8. alice が bob に viewer 共有 → bob が読め、一覧にも出るようになる（[] → [id]）。
	section("⑧ alice：bob に viewer 共有 → bob が読め、一覧にも出る")
	step("share_note "+id+" to=bob", alice.call("share_note", map[string]any{"id": id, "to": "bob", "as": "viewer"}), "viewer タプルを書く")
	step("read_note "+id+"（bob）", bob.call("read_note", map[string]any{"id": id}), "さっきは 403、今度は 200")
	rb1 := bob.call("read_note", map[string]any{})
	step("read_note（一覧・bob）", rb1, "見れる="+listIDs(rb1.structured)+"（共有前は空）")

	// 9. alice の一覧 → 読める id だけ返る。
	section("⑨ alice：一覧 → 読める id だけ返る")
	ra := alice.call("read_note", map[string]any{})
	step("read_note（一覧・alice）", ra, "見れる="+listIDs(ra.structured))

	// 10. bob が x-mcp-user: alice を偽装 → Envoy が claim(bob) で上書き。alice にはなれず 403。
	section("⑩ bob が x-mcp-user: alice を偽装 → それでも bob 扱い（403）")
	bobSpoof := &client{base: envoy, token: bob.token, spoof: "alice"}
	step("share_note "+id+"（偽装 alice）", bobSpoof.call("share_note", map[string]any{"id": id, "to": "carol", "as": "viewer"}), "owner は alice だけ。bob のままなので 403")

	// 11. Envoy を通さず MCP を直叩き → 届かない（MCP のポートは外に出していない）。
	section("⑪ Envoy を通さず MCP を直接叩く → 届かない")
	fmt.Printf("  %-26s → %s\n", "POST mcp:8080（Envoy 迂回）", bypassMCP())

	fmt.Println("\n凡例： 200=通過 / 401=Envoy jwt_authn で拒否 / 403=Envoy ext_authz→PDP で拒否")
}

// bypassMCP は Envoy を通さず MCP を直に叩く。compose で MCP のポートは公開していないので届かない。
func bypassMCP() string {
	req, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	cl := &http.Client{Timeout: 2 * time.Second}
	resp, err := cl.Do(req)
	if err != nil {
		return "届かない（" + oneLine(err.Error()) + "）"
	}
	defer resp.Body.Close()
	return fmt.Sprintf("届いた！ %d（MCP が外に出ている）", resp.StatusCode)
}

func section(title string) { fmt.Printf("\n=== %s ===\n", title) }

func step(label string, r result, note string) {
	line := r.line()
	if note != "" {
		line += "  # " + note
	}
	fmt.Printf("  %-26s → %s\n", label, line)
}

// --- MCP クライアント（initialize → tools/call。どちらも Envoy を通る） ---

type client struct {
	base  string
	token string
	init  bool
	spoof string // セットすると x-mcp-user をこの値で偽装して送る（Envoy が claim で上書きするか見る実験用）
}

func login(issuer, base, name string) *client {
	tok, err := token(issuer, name)
	if err != nil {
		die(fmt.Errorf("%s のトークン取得に失敗: %w", name, err))
	}
	return &client{base: base, token: tok}
}

type result struct {
	status     int  // Envoy or アプリが返した HTTP ステータス
	denied     bool // アプリまで届いた上でツールが「権限が…」を返した場合（基本は Envoy 側で 403 になる）
	text       string
	structured json.RawMessage
	err        string
}

func (r result) line() string {
	if r.err != "" {
		return "err: " + oneLine(r.err)
	}
	switch r.status {
	case http.StatusUnauthorized:
		return "401 ✗ Envoy jwt_authn（検証）で拒否"
	case http.StatusForbidden:
		return "403 ✗ Envoy ext_authz→PDP（判定）で拒否"
	case http.StatusOK:
		if r.denied {
			return "200 ✗ アプリで拒否"
		}
		return "200 ✓ 通過"
	default:
		return fmt.Sprintf("%d %s", r.status, oneLine(r.text))
	}
}

func (c *client) call(tool string, args map[string]any) result {
	if !c.init {
		st, _, err := c.post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2026-07-28","capabilities":{},"clientInfo":{"name":"exp","version":"0"}}}`)
		if err != nil {
			return result{err: err.Error()}
		}
		// initialize で既に弾かれた（検証落ち）なら、そのステータスを返す。
		if st != http.StatusOK {
			return result{status: st}
		}
		c.init = true
	}
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	})
	st, body, err := c.post(string(payload))
	if err != nil {
		return result{err: err.Error()}
	}
	if st != http.StatusOK {
		return result{status: st}
	}
	var resp struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			Structured json.RawMessage `json:"structuredContent"`
			IsError    bool            `json:"isError"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &resp) != nil {
		return result{status: st, err: "解釈不能: " + oneLine(string(body))}
	}
	if resp.Error != nil {
		return result{status: st, err: resp.Error.Message}
	}
	text := ""
	if len(resp.Result.Content) > 0 {
		text = resp.Result.Content[0].Text
	}
	denied := resp.Result.IsError && strings.Contains(text, "権限")
	return result{status: st, denied: denied, text: text, structured: resp.Result.Structured}
}

func (c *client) post(payload string) (int, []byte, error) {
	req, _ := http.NewRequest(http.MethodPost, c.base+"/mcp", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.spoof != "" {
		req.Header.Set("X-Mcp-User", c.spoof) // 偽装。Envoy の jwt_authn が claim の sub で上書きするはず
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, b, nil
}

// token は軽量 issuer から sub=<name> の JWT をもらう。
func token(issuer, sub string) (string, error) {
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

func noteID(structured json.RawMessage) string {
	var n struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(structured, &n)
	return n.ID
}

func listIDs(structured json.RawMessage) string {
	var out struct {
		Notes []struct {
			ID string `json:"id"`
		} `json:"notes"`
	}
	_ = json.Unmarshal(structured, &out)
	ids := make([]string, 0, len(out.Notes))
	for _, n := range out.Notes {
		ids = append(ids, n.ID)
	}
	return "[" + strings.Join(ids, " ") + "]"
}

func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 70 {
		s = s[:70] + "…"
	}
	return s
}

func die(err error) {
	fmt.Fprintln(os.Stderr, "exp: "+err.Error())
	os.Exit(1)
}
