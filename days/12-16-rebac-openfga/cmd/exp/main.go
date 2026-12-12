// exp は実験ドライバ。alice / bob / carol でログインして、メモの作成・共有・読み書き・削除を叩き、
// 「関係（owner / viewer / editor）で認可が決まる」のを表にする。
//
// 判断ロジックは MCP にも exp にも無い。MCP は PDP（AuthZEN）に聞き、PDP は裏の OpenFGA に流すだけ。
// 一覧は Resource Search（OpenFGA の ListObjects）、点チェックは Access Evaluation（OpenFGA の Check）。
package main

import (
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

func main() {
	kc := env("KC", "http://127.0.0.1:8180/realms/mcp")
	mcp := env("MCP", "http://127.0.0.1:8080")

	alice := login(kc, mcp, "alice")
	bob := login(kc, mcp, "bob")
	carol := login(kc, mcp, "carol")

	fmt.Println("関係で認可する。alice がメモを作り、bob に共有する。carol には渡さない。")
	fmt.Println("✓=許可 / ✗=PDP が拒否（メモに触る前に弾く）。一覧は Search、点チェックは Evaluation。")

	section("alice：メモを2枚作る（作った人がオーナー＝owner タプルが書かれる）")
	r := alice.call("write_note", map[string]any{"title": "買い物", "body": "牛乳"})
	n1 := noteID(r.structured)
	step("write_note 買い物", r, "note="+n1)
	r = alice.call("write_note", map[string]any{"title": "日記", "body": "いい天気"})
	n2 := noteID(r.structured)
	step("write_note 日記", r, "note="+n2)

	section("alice：note=" + n1 + " を bob に viewer として共有（viewer タプルを書く）")
	step("share_note "+n1+" to=bob as=viewer",
		alice.call("share_note", map[string]any{"id": n1, "to": "bob", "as": "viewer"}), "")

	section("bob：共有されたものだけ見える")
	r = bob.call("read_note", map[string]any{})
	step("read_note（一覧）", r, "読める="+listIDs(r.structured)+"（"+n2+" は出ない）")
	step("read_note "+n1, bob.call("read_note", map[string]any{"id": n1}), "viewer なので読める")
	step("write_note "+n1, bob.call("write_note", map[string]any{"id": n1, "title": "横取り", "body": "！"}), "viewer は書けない")
	step("read_note "+n2, bob.call("read_note", map[string]any{"id": n2}), "関係なし")

	section("carol：何も共有されていない")
	r = carol.call("read_note", map[string]any{})
	step("read_note（一覧）", r, "読める="+listIDs(r.structured))
	step("read_note "+n1, carol.call("read_note", map[string]any{"id": n1}), "関係なし")

	section("alice：bob を editor に昇格（editor タプルを足す）")
	step("share_note "+n1+" to=bob as=editor",
		alice.call("share_note", map[string]any{"id": n1, "to": "bob", "as": "editor"}), "")
	step("（bob 再び）write_note "+n1,
		bob.call("write_note", map[string]any{"id": n1, "title": "買い物", "body": "牛乳とパン"}), "editor になったので書ける")

	section("片付け：delete はオーナーだけ")
	step("（bob）delete_note "+n1, bob.call("delete_note", map[string]any{"id": n1}), "owner じゃない")
	step("（alice）delete_note "+n2, alice.call("delete_note", map[string]any{"id": n2}), "owner なので消せる")
}

func section(title string) { fmt.Printf("\n=== %s ===\n", title) }

func step(label string, r result, note string) {
	line := r.line()
	if note != "" {
		line += "  # " + note
	}
	fmt.Printf("  %-28s → %s\n", label, line)
}

// --- MCP クライアント（initialize → tools/call） ---

type client struct {
	mcp   string
	token string
	init  bool
}

func login(kc, mcp, name string) *client {
	pass, err := password(name)
	if err != nil {
		die(err)
	}
	token, err := accessToken(kc, name, pass)
	if err != nil {
		die(fmt.Errorf("%s のログインに失敗: %w", name, err))
	}
	return &client{mcp: mcp, token: token}
}

type result struct {
	allowed    bool
	text       string
	structured json.RawMessage
	err        string
}

func (r result) line() string {
	if r.err != "" {
		return "err: " + oneLine(r.err)
	}
	if !r.allowed {
		return "✗ 拒否"
	}
	return "✓ 許可"
}

func (c *client) call(tool string, args map[string]any) result {
	if !c.init {
		if _, err := c.post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2026-07-28","capabilities":{},"clientInfo":{"name":"exp","version":"0"}}}`); err != nil {
			return result{err: err.Error()}
		}
		c.init = true
	}
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	})
	body, err := c.post(string(payload))
	if err != nil {
		return result{err: err.Error()}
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
		return result{err: "解釈不能: " + oneLine(string(body))}
	}
	if resp.Error != nil {
		return result{err: resp.Error.Message}
	}
	text := ""
	if len(resp.Result.Content) > 0 {
		text = resp.Result.Content[0].Text
	}
	// 「権限がありません」で弾かれたものを拒否とみなす。それ以外の isError は allowed=true のまま。
	denied := resp.Result.IsError && strings.Contains(text, "権限")
	return result{allowed: !denied, text: text, structured: resp.Result.Structured}
}

func (c *client) post(payload string) ([]byte, error) {
	req, _ := http.NewRequest(http.MethodPost, c.mcp+"/mcp", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

// --- Keycloak ログイン（手元用 public クライアント cli のパスワード grant） ---

func accessToken(kc, user, pass string) (string, error) {
	form := url.Values{
		"client_id":  {"cli"},
		"username":   {user},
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

// password は keycloak-setup が書いた .passwords から user のパスワードを読む。
func password(user string) (string, error) {
	b, err := os.ReadFile(".passwords")
	if err != nil {
		return "", fmt.Errorf(".passwords が読めない（make up 済み？）: %w", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, user+"="); ok {
			return strings.TrimSpace(v), nil
		}
	}
	return "", fmt.Errorf("%s が .passwords にない", user)
}

func noteID(structured json.RawMessage) string {
	var n struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(structured, &n)
	return n.ID
}

// listIDs は read_note（一覧）の structuredContent（{"notes":[{id},...]}）から id を並べる。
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
	if len(s) > 60 {
		s = s[:60] + "…"
	}
	return s
}

func die(err error) {
	fmt.Fprintln(os.Stderr, "exp: "+err.Error())
	os.Exit(1)
}
