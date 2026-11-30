#!/bin/sh
# 外（Cloudflare 越し）から叩いて、どこで止まるかを見る。make check から呼ぶ。
# MCP_URL・API_KEY・ACCESS_AUTHORIZATION は Terraform の出力から渡される。
set -eu

: "${MCP_URL:?make check から実行してください}"

BODY='{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}'

hit() { # 見出し [curl の追加引数...]
	label=$1
	shift
	printf '%-36s ' "$label"
	curl -s -o /dev/null -w '%{http_code}\n' "$MCP_URL" \
		-H 'Content-Type: application/json' \
		-H 'Accept: application/json, text/event-stream' \
		-H 'MCP-Protocol-Version: 2026-07-28' \
		-H 'Mcp-Method: server/discover' \
		"$@" -d "$BODY"
}

hit "合言葉なし"
if [ -n "${ACCESS_AUTHORIZATION:-}" ]; then # GATE=access
	hit "Authorization：でたらめ" -H 'Authorization: {"cf-access-client-id": "wrong", "cf-access-client-secret": "wrong"}'
	hit "Authorization：サービストークン" -H "Authorization: $ACCESS_AUTHORIZATION"
else # GATE=header
	hit "x-api-key：でたらめ" -H "x-api-key: wrong"
	hit "x-api-key：正しい合言葉" -H "x-api-key: ${API_KEY:-}"
fi
