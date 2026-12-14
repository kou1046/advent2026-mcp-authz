package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/kou1046/advent2026-mcp-authz/days/12-17-abac/internal/authz"
	"github.com/kou1046/advent2026-mcp-authz/days/12-17-abac/internal/notes"
)

// me は、今のリクエストの呼び手（ユーザー名）を取り出す。OpenFGA の user:<name> になる。
func me(ctx context.Context) string {
	s, _ := authz.SubjectFromContext(ctx)
	return s.ID
}

const (
	maxTitle = 100
	maxBody  = 2000
)

func (s *server) toolDefs() []map[string]any {
	readSchema := map[string]any{
		"type":                 "object",
		"properties":           map[string]any{"id": map[string]any{"type": "string"}},
		"additionalProperties": false,
	}
	writeSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":    map[string]any{"type": "string"},
			"title": map[string]any{"type": "string", "maxLength": maxTitle},
			"body":  map[string]any{"type": "string", "maxLength": maxBody},
		},
		"required":             []string{"title", "body"},
		"additionalProperties": false,
	}
	delSchema := map[string]any{
		"type":                 "object",
		"properties":           map[string]any{"id": map[string]any{"type": "string"}},
		"required":             []string{"id"},
		"additionalProperties": false,
	}
	shareSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id": map[string]any{"type": "string"},
			"to": map[string]any{"type": "string"},
			"as": map[string]any{"type": "string", "enum": []string{"viewer", "editor"}},
			// 省略すると無期限。秒を渡すと、その間だけ viewer として見える（時間制限つき共有）。
			"for_seconds": map[string]any{"type": "integer", "minimum": 1},
		},
		"required":             []string{"id", "to", "as"},
		"additionalProperties": false,
	}
	var rs, ws, ds, ss any = readSchema, writeSchema, delSchema, shareSchema
	if s.brk == "bad-schema" {
		rs, ws, ds, ss = nil, nil, nil, nil
	}

	return []map[string]any{
		{
			"name":        "read_note",
			"title":       "メモを読む",
			"description": "読めるメモを読む。id を渡すとその1件、省略すると読める一覧を返す。",
			"inputSchema": rs,
			"annotations": map[string]any{"readOnlyHint": true},
		},
		{
			"name":        "write_note",
			"title":       "メモを書く",
			"description": "id を省略すると新しいメモを作って ID を返す（作った人がオーナー）。id を渡すとそのメモを書き換える。",
			"inputSchema": ws,
			"annotations": map[string]any{"readOnlyHint": false},
		},
		{
			"name":        "delete_note",
			"title":       "メモを消す",
			"description": "id のメモを消す（オーナーだけ）。",
			"inputSchema": ds,
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": true},
		},
		{
			"name":        "share_note",
			"title":       "メモを共有する",
			"description": "id のメモを、相手（to）に閲覧者／編集者（as）として共有する（オーナーだけ）。for_seconds を渡すと、その秒数だけ viewer として見える（時間制限つき）。",
			"inputSchema": ss,
			"annotations": map[string]any{"readOnlyHint": false},
		},
	}
}

// callTool はツールを実行する。各ツールは本処理の前に PDP に聞く（点チェック）か、一覧なら Search する。
// 判断ロジックはこの中に無い。関係での判定は全部 PDP（裏は OpenFGA）。
func (s *server) callTool(ctx context.Context, p params) (map[string]any, *rpcError) {
	args := p.Arguments
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	invalid := &rpcError{Code: codeInvalidParams, Message: "invalid arguments for " + p.Name}
	u := me(ctx)

	switch p.Name {
	case "read_note":
		var in struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(args, &in) != nil {
			return nil, invalid
		}
		// id なし＝一覧。Search（OpenFGA の ListObjects）で「読める id」を聞いてから、その本体だけ取る。
		if in.ID == "" {
			ids, err := s.guard.Search(ctx, authz.ToolReadNote, "note")
			if err != nil {
				return toolError("一覧の権限を確認できませんでした"), nil
			}
			list, err := s.store.ListByIDs(ctx, ids)
			if err != nil {
				return nil, internal(err)
			}
			return toolResult(map[string]any{"notes": list}), nil
		}
		// id あり＝点チェック（viewer か）。許可されてからメモ本体を取る。check-first。
		if err := s.guard.Check(ctx, authz.ToolReadNote, in.ID); err != nil {
			return toolError("権限がありません（read_note " + in.ID + "）"), nil
		}
		n, err := s.store.Get(ctx, in.ID)
		if errors.Is(err, notes.ErrNotFound) {
			return toolError("メモ " + in.ID + " は見つかりません"), nil
		}
		if err != nil {
			return nil, internal(err)
		}
		return toolResult(n), nil

	case "write_note":
		var in struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			Body  string `json:"body"`
		}
		if json.Unmarshal(args, &in) != nil {
			return nil, invalid
		}
		switch {
		case in.Title == "":
			return toolError("title が空です"), nil
		case utf8.RuneCountInString(in.Title) > maxTitle:
			return toolError(fmt.Sprintf("title は %d 文字までです", maxTitle)), nil
		case utf8.RuneCountInString(in.Body) > maxBody:
			return toolError(fmt.Sprintf("body は %d 文字までです", maxBody)), nil
		}

		// id なし＝作成。誰でも作れる（関係の判定は要らない）。作った人を owner にする＝owner タプルを書く。
		if in.ID == "" {
			n, err := s.store.Create(ctx, in.Title, in.Body)
			if err != nil {
				return nil, internal(err)
			}
			if err := s.fga.Write(ctx, "user:"+u, "owner", "note:"+n.ID); err != nil {
				return nil, internal(fmt.Errorf("owner タプルの書き込みに失敗: %w", err))
			}
			return toolResult(n), nil
		}

		// id あり＝書き換え。点チェック（editor か）してから本体を書き換える。check-first。
		if err := s.guard.Check(ctx, authz.ToolWriteNote, in.ID); err != nil {
			return toolError("権限がありません（write_note " + in.ID + "）"), nil
		}
		n, err := s.store.Update(ctx, in.ID, in.Title, in.Body)
		if errors.Is(err, notes.ErrNotFound) {
			return toolError("メモ " + in.ID + " は見つかりません"), nil
		}
		if err != nil {
			return nil, internal(err)
		}
		return toolResult(n), nil

	case "delete_note":
		var in struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(args, &in) != nil || in.ID == "" {
			return nil, invalid
		}
		if err := s.guard.Check(ctx, authz.ToolDeleteNote, in.ID); err != nil {
			return toolError("権限がありません（delete_note " + in.ID + "）"), nil
		}
		if err := s.store.Delete(ctx, in.ID); errors.Is(err, notes.ErrNotFound) {
			return toolError("メモ " + in.ID + " は見つかりません"), nil
		} else if err != nil {
			return nil, internal(err)
		}
		// メモ本体を消したら、関係のタプルも片づける。残すと一覧の逆引きに幽霊 id が出る。
		if err := s.fga.DeleteObject(ctx, "note:"+in.ID); err != nil {
			return nil, internal(fmt.Errorf("関係タプルの削除に失敗: %w", err))
		}
		return toolResult(map[string]any{"deleted": in.ID}), nil

	case "share_note":
		var in struct {
			ID         string `json:"id"`
			To         string `json:"to"`
			As         string `json:"as"`
			ForSeconds int    `json:"for_seconds"`
		}
		if json.Unmarshal(args, &in) != nil || in.ID == "" || in.To == "" {
			return nil, invalid
		}
		if in.As != "viewer" && in.As != "editor" {
			return toolError("as は viewer か editor です"), nil
		}
		// 共有できるのは owner だけ。点チェック（can_share→owner）してから、相手のタプルを書く。
		if err := s.guard.Check(ctx, authz.ToolShareNote, in.ID); err != nil {
			return toolError("権限がありません（share_note " + in.ID + "）"), nil
		}

		// for_seconds つき＝時間制限つき共有。関係（viewer）に condition を添えたタプルを書く。
		// 期限（grant_time + grant_duration）はタプルに保存し、判定のとき「いま何時か」と突き合わせる。
		if in.ForSeconds > 0 {
			if in.As != "viewer" {
				return toolError("時間制限つき共有は as=viewer のときだけです"), nil
			}
			// 期限切れでも viewer タプルは OpenFGA に残る。同じ相手にもう一度貸すには、残った古いタプルを
			// 先に消してから書く（でないと「同じタプルは二度書けない」で失敗する）。掃除は急がなくていいが、要る。
			if err := s.fga.Delete(ctx, "user:"+in.To, "viewer", "note:"+in.ID); err != nil {
				return nil, internal(fmt.Errorf("古い共有タプルの削除に失敗: %w", err))
			}
			d := time.Duration(in.ForSeconds) * time.Second
			if err := s.fga.WriteGrant(ctx, "user:"+in.To, "viewer", "note:"+in.ID, time.Now(), d); err != nil {
				return nil, internal(fmt.Errorf("期限つき共有タプルの書き込みに失敗: %w", err))
			}
			return toolResult(map[string]any{"shared": in.ID, "to": in.To, "as": "viewer", "for_seconds": in.ForSeconds}), nil
		}

		if err := s.fga.Write(ctx, "user:"+in.To, in.As, "note:"+in.ID); err != nil {
			return nil, internal(fmt.Errorf("共有タプルの書き込みに失敗: %w", err))
		}
		return toolResult(map[string]any{"shared": in.ID, "to": in.To, "as": in.As}), nil
	}
	return nil, &rpcError{Code: codeInvalidParams, Message: "Unknown tool: " + p.Name}
}

// toolResult は構造化した結果と、同じ中身の JSON テキストを両方返す。
func toolResult(v any) map[string]any {
	b, _ := json.Marshal(v)
	return map[string]any{
		"content":           []map[string]any{{"type": "text", "text": string(b)}},
		"structuredContent": v,
		"isError":           false,
	}
}

func toolError(msg string) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": msg}},
		"isError": true,
	}
}

func internal(err error) *rpcError {
	return &rpcError{status: http.StatusInternalServerError, Code: -32603, Message: "internal error: " + err.Error()}
}
