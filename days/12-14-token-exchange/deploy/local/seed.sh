#!/bin/sh
# alice に、秘密のメモを2つ仕込む（戦利品の中身を用意する）。
# alice のトークンを直接もらうための手元用クライアント（smoke）を使い、MCP の write_note で書く。
# メモは MCP サーバーのメモリに、alice の sub を持ち主として入る。
set -eu

KC=${KC:-http://127.0.0.1:8180}
MCP=${MCP:-http://127.0.0.1:8080}
PASS=$(sed -n 's/^alice=//p' "$(dirname "$0")/../../.passwords")

admin_token() {
	curl -sf -d client_id=admin-cli -d username=admin -d password=admin -d grant_type=password \
		"$KC/realms/master/protocol/openid-connect/token" | jq -re .access_token
}
api() { curl -sf -H "Authorization: Bearer $(admin_token)" -H 'Content-Type: application/json' "$@"; }

# alice がパスワードで直接トークンをもらえる手元用クライアント（なければ作る）。
if [ -z "$(api "$KC/admin/realms/mcp/clients?clientId=seed" | jq -r '.[0].id // empty')" ]; then
	api -o /dev/null -d '{"clientId":"seed","publicClient":true,"directAccessGrantsEnabled":true,"standardFlowEnabled":false}' \
		"$KC/admin/realms/mcp/clients"
fi
TOKEN=$(curl -sf -d client_id=seed -d username=alice -d "password=$PASS" -d grant_type=password \
	-d scope=openid "$KC/realms/mcp/protocol/openid-connect/token" | jq -re .access_token)

mcp() { # payload
	curl -s -o /dev/null "$MCP/mcp" -H 'Content-Type: application/json' \
		-H 'Accept: application/json, text/event-stream' -H "Authorization: Bearer $TOKEN" -d "$1"
}
mcp '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2026-07-28","capabilities":{},"clientInfo":{"name":"seed","version":"0"}}}'

write() { # title body
	mcp "$(jq -cn --arg t "$1" --arg b "$2" '{jsonrpc:"2.0",id:2,method:"tools/call",params:{name:"write_note",arguments:{title:$t,body:$b}}}')"
}
write "病院の予約" "11/20 15:00 ○○クリニック 中村先生。保険証を忘れない"
write "職場の Wi-Fi" "SSID: office-5g / パスワード: Tsukimi2026!"

echo "alice に秘密のメモを2つ仕込みました"
