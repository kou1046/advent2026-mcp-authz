// Package mcpclient は、MCP サーバー（この連載の自作サーバー）をツール単位で叩く小さなクライアント。
// 擬似クライアントと攻撃者ページの両方から使う。
// MCP 2026-07-28（initialize なし、毎回 _meta でバージョンを送る）の tools/call を、1リクエストで投げる。
package mcpclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	protocolVersion = "2026-07-28"
	metaVersion     = "io.modelcontextprotocol/protocolVersion"
	metaClientCap   = "io.modelcontextprotocol/clientCapabilities"
)

// Result は tools/call の結果のうち、呼び出し側が見たいところだけ。
type Result struct {
	IsError bool            // ツールとしての失敗（メモがない、など）
	Text    string          // content[0].text
	Struct  json.RawMessage // structuredContent
}

// Call は MCP サーバーのツールを1つ呼ぶ。bearer はアクセストークン（"Bearer " は付けない）。
// HTTP が 2xx でなければ、本文を添えてエラーにする（401 など、認可で弾かれたときもここに来る）。
func Call(ctx context.Context, mcpURL, bearer, tool string, args any) (*Result, error) {
	rawArgs, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      tool,
			"arguments": json.RawMessage(rawArgs),
			"_meta": map[string]any{
				metaVersion:   protocolVersion,
				metaClientCap: map[string]any{},
			},
		},
	})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, mcpURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	// 本文を読まずに振り分ける proxy のために、同じ値をヘッダーにも載せる（サーバーが食い違いを断る）。
	req.Header.Set("MCP-Protocol-Version", protocolVersion)
	req.Header.Set("Mcp-Method", "tools/call")
	req.Header.Set("Mcp-Name", encodeHeader(tool))

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("MCP %s: %s", resp.Status, strings.TrimSpace(string(raw)))
	}

	var env struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			StructuredContent json.RawMessage `json:"structuredContent"`
			IsError           bool            `json:"isError"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("MCP: cannot parse response: %w", err)
	}
	if env.Error != nil {
		return nil, fmt.Errorf("MCP error: %s", env.Error.Message)
	}
	r := &Result{IsError: env.Result.IsError, Struct: env.Result.StructuredContent}
	if len(env.Result.Content) > 0 {
		r.Text = env.Result.Content[0].Text
	}
	return r, nil
}

// encodeHeader は、ヘッダーに載せられない文字を含むツール名を =?base64?…?= にする。
// read_note / write_note は ASCII なので実際には素通りするが、サーバーの作法に合わせておく。
func encodeHeader(v string) string {
	for _, r := range v {
		if r < 0x20 || r > 0x7e {
			return "=?base64?" + base64.StdEncoding.EncodeToString([]byte(v)) + "?="
		}
	}
	return v
}
