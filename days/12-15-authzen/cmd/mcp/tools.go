package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"unicode/utf8"

	"github.com/kou1046/advent2026-mcp-authz/days/12-15-authzen/internal/authz"
	"github.com/kou1046/advent2026-mcp-authz/days/12-15-authzen/internal/notes"
)

// ownerKey は、通ったトークンの持ち主（iss / sub）を context に入れておくためのキー。
type ctxKey int

const ownerKey ctxKey = 0

// withOwner は、トークンの iss / sub を「メモの持ち主」として context に積む（Day 7 の owner 絞り用）。
func withOwner(ctx context.Context, claims map[string]any) context.Context {
	iss, _ := claims["iss"].(string)
	sub, _ := claims["sub"].(string)
	return context.WithValue(ctx, ownerKey, notes.Owner{Iss: iss, Sub: sub})
}

// owner は、今のリクエストの持ち主（iss / sub）を取り出す。
func owner(ctx context.Context) notes.Owner {
	o, _ := ctx.Value(ownerKey).(notes.Owner)
	return o
}

const (
	maxTitle = 100
	maxBody  = 2000
)

func (s *server) toolDefs() []map[string]any {
	idSchema := map[string]any{
		"type":                 "object",
		"properties":           map[string]any{"id": map[string]any{"type": "string"}},
		"additionalProperties": false,
	}
	writeSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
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
	var rs, ws, ds any = idSchema, writeSchema, delSchema
	if s.brk == "bad-schema" {
		rs, ws, ds = nil, nil, nil
	}

	return []map[string]any{
		{
			"name":        "read_note",
			"title":       "メモを読む",
			"description": "自分のメモを読む。id を渡すとその1件、省略すると一覧を返す。",
			"inputSchema": rs,
			"annotations": map[string]any{"readOnlyHint": true},
		},
		{
			"name":        "write_note",
			"title":       "メモを書く",
			"description": "新しいメモを書いて、その ID を返す。",
			"inputSchema": ws,
			"annotations": map[string]any{"readOnlyHint": false},
		},
		{
			"name":        "delete_note",
			"title":       "メモを消す",
			"description": "id のメモを消す。",
			"inputSchema": ds,
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": true},
		},
	}
}

// callTool はツールを実行する。本処理の前に、まず PDP に「この操作、していい？」を聞く（PEP の強制）。
func (s *server) callTool(ctx context.Context, p params) (map[string]any, *rpcError) {
	args := p.Arguments
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	invalid := &rpcError{Code: codeInvalidParams, Message: "invalid arguments for " + p.Name}

	// --- 認可（PEP）：ツール実行の前に PDP に聞く。許可されなければ弾く。check-first。---
	if err := s.guard.Check(ctx, authz.ToolName(p.Name), argID(args)); err != nil {
		return toolError("権限がありません（" + p.Name + "）"), nil
	}

	me := owner(ctx)

	switch p.Name {
	case "read_note":
		var in struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(args, &in) != nil {
			return nil, invalid
		}
		if in.ID == "" {
			mine, err := s.store.List(ctx, me)
			if err != nil {
				return nil, internal(err)
			}
			return toolResult(map[string]any{"notes": mine}), nil
		}
		n, err := s.store.Get(ctx, me, in.ID)
		if errors.Is(err, notes.ErrNotFound) {
			return toolError("メモ " + in.ID + " は見つかりません"), nil
		}
		if err != nil {
			return nil, internal(err)
		}
		return toolResult(n), nil

	case "write_note":
		var in struct {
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
		n, err := s.store.Create(ctx, me, in.Title, in.Body)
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
		err := s.store.Delete(ctx, me, in.ID)
		if errors.Is(err, notes.ErrNotFound) {
			return toolError("メモ " + in.ID + " は見つかりません"), nil
		}
		if err != nil {
			return nil, internal(err)
		}
		return toolResult(map[string]any{"deleted": in.ID}), nil
	}
	return nil, &rpcError{Code: codeInvalidParams, Message: "Unknown tool: " + p.Name}
}

// argID は引数から id を best-effort で取る（無ければ空）。
func argID(args json.RawMessage) string {
	var a struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(args, &a)
	return a.ID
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
