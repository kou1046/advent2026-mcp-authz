// exp は実験ドライバ。reader / writer / admin の3人でログインして、
// それぞれ read_note / write_note / delete_note を叩き、PDP が許可したか拒否したかを表にする。
//
// 判断ロジックは MCP にも exp にも無い。MCP は PDP（AuthZEN）に聞くだけ。
// だから policy.yaml を差し替える（make grow）だけで、この表の結果が変わる。MCP は無改修。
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

type user struct {
	name string // Keycloak のユーザー名 ＝ 役割名
}

func main() {
	kc := env("KC", "http://127.0.0.1:8180/realms/mcp")
	mcp := env("MCP", "http://127.0.0.1:8080")
	users := []user{{"reader"}, {"writer"}, {"admin"}}

	fmt.Println("3人（reader / writer / admin）が、それぞれ read_note / write_note / delete_note を叩く。")
	fmt.Println("PDP に聞いて、許可されたか拒否されたかだけを見る（メモの中身は本題じゃない）。")
	fmt.Println()

	for _, u := range users {
		pass, err := password(u.name)
		if err != nil {
			die(err)
		}
		token, err := accessToken(kc, u.name, pass)
		if err != nil {
			die(fmt.Errorf("%s のログインに失敗: %w", u.name, err))
		}
		c := newClient(mcp, token)

		// write を先に試す（成功したら、その id を delete の対象に使う）。
		rRead := c.call("read_note", map[string]any{})
		rWrite := c.call("write_note", map[string]any{"title": u.name + " のメモ", "body": "hello"})
		delArgs := map[string]any{"id": "n1"}
		if id := noteID(rWrite.structured); id != "" {
			delArgs["id"] = id
		}
		rDelete := c.call("delete_note", delArgs)

		fmt.Printf("=== %s でログイン ===\n", u.name)
		fmt.Printf("  %-12s → %s\n", "read_note", rRead.line())
		fmt.Printf("  %-12s → %s\n", "write_note", rWrite.line())
		fmt.Printf("  %-12s → %s\n", "delete_note", rDelete.line())
		fmt.Println()
	}

	fmt.Println("✓=PDP が許可 / ✗=PDP が拒否。拒否は『メモを取りに行く前に』弾いている（check-first）。")
}

// --- MCP クライアント（initialize → tools/call） ---

type client struct {
	mcp   string
	token string
	init  bool
}

func newClient(mcp, token string) *client { return &client{mcp: mcp, token: token} }

type result struct {
	allowed    bool   // PDP が許可したか（＝「権限がありません」で弾かれていないか）
	text       string // ツールの結果テキスト（1行目）
	structured json.RawMessage
	err        string
}

func (r result) line() string {
	if r.err != "" {
		return "err: " + oneLine(r.err)
	}
	if !r.allowed {
		return "✗ 拒否（PDP decision=false）"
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
	// 「権限がありません」で弾かれたものを拒否とみなす。それ以外の isError（メモが無い等）は
	// 「PDP は許可したが、ツールとしては失敗」なので allowed=true のまま。
	denied := resp.Result.IsError && strings.Contains(text, "権限がありません")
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
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 40 {
		s = s[:40] + "…"
	}
	return s
}

func die(err error) {
	fmt.Fprintln(os.Stderr, "exp: "+err.Error())
	os.Exit(1)
}
