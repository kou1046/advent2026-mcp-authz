#!/bin/sh
# Keycloak に realm「mcp」を作り、token exchange を試せるようにする。
#
#   - alice        … 被害者。seed クライアントでパスワードgrantからトークンをもらう（aud=mcp-server）。
#   - mcp-server   … MCP サーバー自身のクライアント。confidential で、standard token exchange を ON にする。
#                    （交換の「要求側」。26.2 以降の V2 はデフォルト有効（ラボは 26.6）なので --features は要らない。）
#   - downstream-a/b/c … 下流 API のクライアント（＝ audience の識別子）。ログインはしない。
#
# アクセストークンの aud は client scope で入れる：
#   - mcp-audience（realm 既定）     … すべてのトークンに aud=mcp-server を足す（alice のトークン → aud=mcp-server）。
#   - downstream-auds（mcp-server に既定）… aud=downstream-a/b/c を足す。exchange で audience=downstream-x を指定して1枚に絞る。
#
# 開発モードの Keycloak はコンテナを作り直すと中身が消えるので、立ち上げるたびに流す。
set -eu

KC=${KC:-http://127.0.0.1:8180}
REALM=mcp
PASSWORDS=${PASSWORDS:-$(dirname "$0")/../../.passwords}
MCP_SECRET=${MCP_CLIENT_SECRET:-mcp-secret}

echo "Keycloak の起動を待っています…"
until curl -sf -o /dev/null "$KC/realms/master"; do sleep 2; done

admin_token() {
	curl -sf -d client_id=admin-cli -d username=admin -d password=admin -d grant_type=password \
		"$KC/realms/master/protocol/openid-connect/token" | jq -re .access_token
}
api() { curl -sf -H "Authorization: Bearer $(admin_token)" -H 'Content-Type: application/json' "$@"; }
until api -o /dev/null "$KC/admin/realms/master"; do sleep 2; done

# 管理画面を手元から使えるように、master realm の frontendUrl を手元の URL にする。
api -o /dev/null -X PUT -d "{\"attributes\":{\"frontendUrl\":\"$KC\"}}" "$KC/admin/realms/master"

# realm とユーザー（alice）。パスワードは起動のたびにランダム。
if ! api -o /dev/null "$KC/admin/realms/$REALM"; then
	until api -o /dev/null -d "{\"realm\":\"$REALM\",\"enabled\":true}" "$KC/admin/realms" || api -o /dev/null "$KC/admin/realms/$REALM"; do sleep 2; done
	PASS=$(openssl rand -hex 8)
	api -o /dev/null -d "$(jq -cn --arg p "$PASS" '{username:"alice",enabled:true,email:"alice@example.com",emailVerified:true,firstName:"Alice",lastName:"Example",credentials:[{type:"password",value:$p,temporary:false}]}')" \
		"$KC/admin/realms/$REALM/users"
	echo "alice=$PASS" > "$PASSWORDS"
fi

R="$KC/admin/realms/$REALM"

# クライアントを作るヘルパ（clientId で冪等）。$1=JSON
ensure_client() {
	cid=$(echo "$1" | jq -r .clientId)
	if [ -z "$(api "$R/clients?clientId=$cid" | jq -r '.[0].id // empty')" ]; then
		api -o /dev/null -d "$1" "$R/clients"
	fi
}

# alice がパスワードで直接トークンをもらえる手元用クライアント。
ensure_client '{"clientId":"seed","publicClient":true,"directAccessGrantsEnabled":true,"standardFlowEnabled":false}'

# MCP サーバー自身のクライアント。confidential＋standard token exchange ON（交換の要求側）。
ensure_client "$(jq -cn --arg s "$MCP_SECRET" '{clientId:"mcp-server",enabled:true,publicClient:false,secret:$s,standardFlowEnabled:false,directAccessGrantsEnabled:false,serviceAccountsEnabled:false,attributes:{"standard.token.exchange.enabled":"true"}}')"

# 下流 API のクライアント（＝ audience の識別子。ログインはしない）。
for d in a b c; do
	ensure_client "{\"clientId\":\"downstream-$d\",\"enabled\":true,\"publicClient\":false,\"standardFlowEnabled\":false,\"directAccessGrantsEnabled\":false}"
done

# client scope を作るヘルパ。$1=name → scope id を返す（stdout）。
ensure_scope() {
	sid=$(api "$R/client-scopes" | jq -r --arg n "$1" '.[] | select(.name==$n) | .id')
	if [ -z "$sid" ]; then
		api -o /dev/null -d "{\"name\":\"$1\",\"protocol\":\"openid-connect\",\"attributes\":{\"include.in.token.scope\":\"false\",\"display.on.consent.screen\":\"false\"}}" "$R/client-scopes"
		sid=$(api "$R/client-scopes" | jq -r --arg n "$1" '.[] | select(.name==$n) | .id')
	fi
	echo "$sid"
}

# audience mapper を client scope に足すヘルパ（同名があれば作り直し）。$1=scopeId $2=mapperName $3=clientId(audience)
add_audience_mapper() {
	existing=$(api "$R/client-scopes/$1/protocol-mappers/models" | jq -r --arg n "$2" '.[] | select(.name==$n) | .id')
	[ -n "$existing" ] && api -o /dev/null -X DELETE "$R/client-scopes/$1/protocol-mappers/models/$existing"
	api -o /dev/null -d "{\"name\":\"$2\",\"protocol\":\"openid-connect\",\"protocolMapper\":\"oidc-audience-mapper\",\"config\":{\"included.client.audience\":\"$3\",\"access.token.claim\":\"true\",\"id.token.claim\":\"false\"}}" \
		"$R/client-scopes/$1/protocol-mappers/models"
}

# mcp-audience：alice のトークンに aud=mcp-server を足す。
# realm の既定（default-default）は「あとから作るクライアント」にしか効かないので、
# 先に作った seed には明示的にも付ける。
MCP_AUD_SID=$(ensure_scope mcp-audience)
add_audience_mapper "$MCP_AUD_SID" audience mcp-server
api -o /dev/null -X PUT "$R/default-default-client-scopes/$MCP_AUD_SID"
SEED_CID=$(api "$R/clients?clientId=seed" | jq -r '.[0].id')
api -o /dev/null -X PUT "$R/clients/$SEED_CID/default-client-scopes/$MCP_AUD_SID"

# downstream-auds：aud=downstream-a/b/c を足す。mcp-server の既定スコープにする（交換の結果に乗る）。
DS_SID=$(ensure_scope downstream-auds)
for d in a b c; do
	add_audience_mapper "$DS_SID" "aud-$d" "downstream-$d"
done
MCP_CID=$(api "$R/clients?clientId=mcp-server" | jq -r '.[0].id')
api -o /dev/null -X PUT "$R/clients/$MCP_CID/default-client-scopes/$DS_SID"

echo "realm「${REALM}」の準備ができました（standard token exchange 有効）"
echo "  ユーザー: $(cat "$PASSWORDS" | sed 's/=/ ／ パスワード /')"
echo "  MCP クライアント: mcp-server ／ secret ${MCP_SECRET}"
echo "  下流: downstream-a（乗っ取られ役）／ downstream-b ／ downstream-c"
