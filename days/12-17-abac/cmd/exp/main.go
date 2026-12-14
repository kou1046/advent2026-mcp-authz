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

// 期限つき共有の秒数。make share が共有、make exp（read-only）を時間をおいて叩き直すと結果が変わる。
// 手でコマンドを打ち直して「期限内→期限切れ」を見られるよう、少し長めにしてある。
const shareSeconds = 10

// sharedFile は「いま期限つきで貸しているメモ」の id を置く。make share と make exp（別プロセス）の
// 待ち合わせと、同じメモを carol にもう一度貸せるか（二重書き込み）の確認に使う。
const sharedFile = ".shared-note"

func main() {
	kc := env("KC", "http://127.0.0.1:8180/realms/mcp")
	mcp := env("MCP", "http://127.0.0.1:8080")

	mode := "read"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	switch mode {
	case "share":
		doShare(kc, mcp)
	case "read":
		doRead(kc, mcp)
	default:
		die(fmt.Errorf("usage: exp [share|read]"))
	}
}

// doShare は alice が carol に、メモを shareSeconds 秒だけ viewer 共有する（期限つき＝ABAC）。
// 同じメモを使い回す（.shared-note に id を残す）ので、期限切れ後に make share をもう一度叩くと
// 「同じ相手にもう一度貸せるか」（残った古いタプルとの二重書き込み）も確かめられる。
// 貸した直後に carol の読みも見せる（この時点は期限内なので ✓）。
func doShare(kc, mcp string) {
	alice := login(kc, mcp, "alice")

	id := readSharedID()
	if id == "" {
		section("alice：共有するメモを作る（owner）")
		r := alice.call("write_note", map[string]any{"title": "共有メモ", "body": "期限つきで貸す"})
		id = noteID(r.structured)
		if id == "" {
			die(fmt.Errorf("メモ作成に失敗: %s", r.line()))
		}
		writeSharedID(id)
		step("write_note", r, "note="+id)
	}

	section(fmt.Sprintf("alice：note=%s を carol に %d秒だけ viewer 共有（期限つき＝ABAC）", id, shareSeconds))
	step("share_note "+id+" to=carol for="+fmt.Sprint(shareSeconds)+"s",
		alice.call("share_note", map[string]any{"id": id, "to": "carol", "as": "viewer", "for_seconds": shareSeconds}),
		fmt.Sprintf("関係に condition（now < 期限）を添える。あと %d秒で切れる", shareSeconds))

	fmt.Printf("\n→ すぐ `make exp` を叩けば carol は読めます（期限内）。%d秒すぎてから叩き直すと、同じコマンドが弾かれます。\n", shareSeconds)
}

// doRead は carol が、自分の見れるメモを読む（read-only）。make exp を時間をおいて叩き直すと、
// 同じコマンドなのに結果が変わる（期限内＝読める／期限切れ＝一覧からも消える）。
func doRead(kc, mcp string) {
	carol := login(kc, mcp, "carol")
	id := readSharedID()

	section("carol：自分の見れるメモを読む（read-only。時間をおいて make exp を叩き直す）")
	r := carol.call("read_note", map[string]any{})
	step("read_note（一覧）", r, "見れる="+listIDs(r.structured))
	if id != "" {
		step("read_note "+id, carol.call("read_note", map[string]any{"id": id}), "期限内なら読める／切れたら弾かれる")
	}
}

func readSharedID() string {
	b, err := os.ReadFile(sharedFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func writeSharedID(id string) { _ = os.WriteFile(sharedFile, []byte(id+"\n"), 0o644) }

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
