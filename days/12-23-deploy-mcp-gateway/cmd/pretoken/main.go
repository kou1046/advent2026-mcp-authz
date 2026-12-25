// Command pretoken は Cognito の Pre-Token-Generation トリガー（V2）。
// ユーザーのアクセストークンに mcp-a/invoke・mcp-b/invoke のスコープを足す。
//
// なぜ要るか：
//   Cognito の token exchange はダウンスコープ専用で、「要求スコープは subject token に
//   含まれ、かつ audience の resource server に属する」必要がある。ところがゲートウェイ用の
//   ユーザートークン（aud=gateway）は、authorize では gateway/invoke しか載せられない
//   （mcp-a/invoke を足そうとすると invalid_target で弾かれる＝別 resource server のスコープは
//   その aud に乗らない）。そこで「トークンを作るその瞬間」にここで注入する。
//   これで集約サーバー(aggregator)が aud を mcp-a / mcp-b に付け替える交換が成立する。
//
// 注入するスコープは SCOPES_TO_ADD（カンマ区切り）で差し替えられる。
package main

import (
	"context"
	"os"
	"strings"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
)

func scopesToAdd() []string {
	v := os.Getenv("SCOPES_TO_ADD")
	if v == "" {
		v = "mcp-a/invoke,mcp-b/invoke"
	}
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func handler(_ context.Context, event events.CognitoEventUserPoolsPreTokenGenV2_0) (events.CognitoEventUserPoolsPreTokenGenV2_0, error) {
	// アクセストークンにだけ足す（ID トークンは触らない）。
	event.Response.ClaimsAndScopeOverrideDetails.AccessTokenGeneration.ScopesToAdd = scopesToAdd()
	return event, nil
}

func main() {
	lambda.Start(handler)
}
