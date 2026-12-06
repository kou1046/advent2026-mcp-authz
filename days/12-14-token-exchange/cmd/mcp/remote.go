package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// tokenKey は、通ったトークンそのもの（生の JWT）を context に入れておくためのキー。
// 下流を叩くとき、passthrough ならこれをそのまま渡し、exchange ならこれを subject_token にする。
const tokenKey ctxKey = 1

func withToken(ctx context.Context, raw string) context.Context {
	return context.WithValue(ctx, tokenKey, raw)
}

func subjectToken(ctx context.Context) string {
	s, _ := ctx.Value(tokenKey).(string)
	return s
}

// readRemote は、下流 API を alice として叩くツール。
//   - passthrough モード：受け取ったトークン（aud=MCP）を、そのまま下流へ渡す。← 今日の落とし穴
//   - exchange モード    ：下流を叩く前に、認可サーバーで aud=下流 のトークンに取り替えてから渡す。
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

	token := subjectToken(ctx)
	sent := "passthrough（受け取った aud=MCP のトークンをそのまま）"
	if s.mode == "exchange" {
		aud := fmt.Sprintf(s.downstreamAud, svc) // 例: downstream-a
		exchanged, err := s.exchange(token, aud)
		if err != nil {
			return toolError("token exchange に失敗: " + err.Error()), nil
		}
		token = exchanged
		sent = "exchange（aud=" + aud + " の新しいトークンに取り替えて）"
	}

	status, body, err := callDownstream(base, token)
	if err != nil {
		return toolError("下流 " + svc + " への呼び出しに失敗: " + err.Error()), nil
	}
	s.logger.Info("read_remote",
		"service", svc, "mode", s.mode, "downstream", base, "status", status)
	return toolResult(map[string]any{
		"service": svc,
		"mode":    s.mode,
		"sent":    sent,
		"status":  status,
		"body":    string(body), // 下流が 401 のときは平文が返るので、JSON 断定せず文字列で持つ
	}), nil
}

// exchange は、手持ちのトークン（subject_token）を、認可サーバーで aud=下流 のトークンに取り替える。
// Keycloak の standard token exchange（RFC 8693）。要求側（MCP）は confidential client で、secret で名乗る。
func (s *server) exchange(subject, audience string) (string, error) {
	form := url.Values{
		"grant_type":           {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"subject_token":        {subject},
		"subject_token_type":   {"urn:ietf:params:oauth:token-type:access_token"},
		"requested_token_type": {"urn:ietf:params:oauth:token-type:access_token"},
		"audience":             {audience}, // aud を下流1枚に絞り込む
		"client_id":            {s.clientID},
		"client_secret":        {s.clientSecret},
	}
	resp, err := http.PostForm(s.exchangeURL, form)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxRequest))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token endpoint %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if json.Unmarshal(b, &out) != nil || out.AccessToken == "" {
		return "", fmt.Errorf("no access_token in exchange response")
	}
	return out.AccessToken, nil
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
