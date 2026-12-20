package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// tokenKey は、通ったトークンそのもの（生の JWT）を context に入れておくためのキー。
// 下流を叩くとき、これをそのまま付けて出す。
const tokenKey ctxKey = 1

func withToken(ctx context.Context, raw string) context.Context {
	return context.WithValue(ctx, tokenKey, raw)
}

func subjectToken(ctx context.Context) string {
	s, _ := ctx.Value(tokenKey).(string)
	return s
}

// readRemote は、下流 API を alice として叩くツール。
//
// 12/14 では、ここで認可サーバーに token exchange を頼んでいた。12/19 で、その仕事は出口の gateway（Envoy）に剥がした。
// だから MCP は、受け取ったトークン（aud=MCP）を付けたまま出すだけ。交換のコードも、secret も、認可サーバーの場所も、もう持っていない。
// 下流のベース URL は gateway を指している（例 http://gateway:10001/a）。下流に届く前に、gateway が aud=下流 のトークンに付け替える。
func (s *server) readRemote(ctx context.Context, args json.RawMessage) (map[string]any, *rpcError) {
	var in struct {
		Service string `json:"service"`
	}
	if json.Unmarshal(args, &in) != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: "invalid arguments for read_remote"}
	}
	svc := strings.ToLower(strings.TrimSpace(in.Service))
	base, ok := s.downstreams[svc]
	if !ok {
		return toolError("知らない下流です: " + in.Service + "（a / b / c）"), nil
	}

	status, body, err := callDownstream(base, subjectToken(ctx))
	if err != nil {
		return toolError("下流 " + svc + " への呼び出しに失敗: " + err.Error()), nil
	}
	s.logger.Info("read_remote", "service", svc, "downstream", base, "status", status)
	return toolResult(map[string]any{
		"service": svc,
		"sent":    "受け取った aud=MCP のトークンを付けたまま（付け替えは出口の gateway の仕事）",
		"via":     base,
		"status":  status,
		"body":    string(body), // 下流や gateway が断ったときは平文が返るので、JSON 断定せず文字列で持つ
	}), nil
}

// callDownstream は、下流 API を Bearer トークンで GET する。
func callDownstream(base, token string) (int, []byte, error) {
	req, err := http.NewRequest(http.MethodGet, base+"/", nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxRequest))
	return resp.StatusCode, b, nil
}
