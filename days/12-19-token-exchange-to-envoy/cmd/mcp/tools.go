package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"unicode/utf8"

	"github.com/kou1046/advent2026-mcp-authz/days/12-19-token-exchange-to-envoy/internal/notes"
)

// ownerKey は、通ったトークンの sub を context に入れておくためのキー。
type ctxKey int

const ownerKey ctxKey = 0

// withOwner は、トークンの sub を「メモの持ち主」として context に積む。
func withOwner(ctx context.Context, claims map[string]any) context.Context {
	sub, _ := claims["sub"].(string)
	return context.WithValue(ctx, ownerKey, sub)
}

// owner は、今のリクエストの持ち主（sub）を取り出す。
func owner(ctx context.Context) string {
	s, _ := ctx.Value(ownerKey).(string)
	return s
}

const (
	maxTitle = 100
	maxBody  = 2000
)

func (s *server) toolDefs() []map[string]any {
	readSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id": map[string]any{"type": "string", "description": "読むメモの ID。省略すると一覧を返す"},
		},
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
	var rs, ws any = readSchema, writeSchema
	if s.brk == "bad-schema" {
		rs, ws = nil, nil
	}

	defs := []map[string]any{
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
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": false},
		},
	}
	// 12/14：下流 API を alice として叩くツール。mode=off のときは出さない。
	if s.mode != "off" {
		remoteSchema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"service": map[string]any{"type": "string", "description": "叩く下流（a / b / c）"},
			},
			"required":             []string{"service"},
			"additionalProperties": false,
		}
		var rms any = remoteSchema
		if s.brk == "bad-schema" {
			rms = nil
		}
		defs = append(defs, map[string]any{
			"name":        "read_remote",
			"title":       "下流 API を読む",
			"description": "下流 API を alice として叩いて、結果を返す。",
			"inputSchema": rms,
			"annotations": map[string]any{"readOnlyHint": true},
		})
	}
	return defs
}

// callTool はツールを実行する。知らないツールや形の崩れた引数はプロトコルのエラー、
// 「メモがない」「長すぎる」のようなツールとしての失敗は isError の結果で返す。
func (s *server) callTool(ctx context.Context, p params) (map[string]any, *rpcError) {
	args := p.Arguments
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	invalid := &rpcError{Code: codeInvalidParams, Message: "invalid arguments for " + p.Name}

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
			all, err := s.store.List(ctx)
			if err != nil {
				return nil, internal(err)
			}
			// 自分（トークンの sub）のメモだけ返す。
			mine := make([]notes.Note, 0, len(all))
			for _, n := range all {
				if n.Owner == me {
					mine = append(mine, n)
				}
			}
			return toolResult(map[string]any{"notes": mine}), nil
		}
		n, err := s.store.Get(ctx, in.ID)
		if errors.Is(err, notes.ErrNotFound) || (err == nil && n.Owner != me) {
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

	case "read_remote":
		if s.mode == "off" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "Unknown tool: " + p.Name}
		}
		return s.readRemote(ctx, args)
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
