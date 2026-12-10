#!/bin/sh
# Keycloak に realm「mcp」を作り、capability を realm role で配る。
#
#   - ロール reader / writer / admin … ユーザーに付ける「できること」。
#   - ユーザー reader / writer / admin … それぞれ同名のロールを1つ持つ。パスワードはランダム（.passwords）。
#   - クライアント cli … 手元用の public クライアント（パスワード grant でトークンをもらう）。
#
# アクセストークンには：
#   - realm_access.roles … Keycloak 既定の roles スコープで自動的に入る（PDP はこれを見る）。
#   - aud=mcp-server      … client scope「mcp-audience」の audience mapper で足す（MCP の aud 検証用）。
#
# 開発モードの Keycloak はコンテナを作り直すと中身が消えるので、立ち上げるたびに流す。
set -eu

KC=${KC:-http://127.0.0.1:8180}
REALM=mcp
PASSWORDS=${PASSWORDS:-$(dirname "$0")/../../.passwords}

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

# realm。
if ! api -o /dev/null "$KC/admin/realms/$REALM"; then
	until api -o /dev/null -d "{\"realm\":\"$REALM\",\"enabled\":true}" "$KC/admin/realms" || api -o /dev/null "$KC/admin/realms/$REALM"; do sleep 2; done
fi

R="$KC/admin/realms/$REALM"

# realm ロール（冪等）。
for role in reader writer admin; do
	if [ -z "$(api "$R/roles/$role" 2>/dev/null | jq -r '.name // empty')" ]; then
		api -o /dev/null -d "{\"name\":\"$role\"}" "$R/roles"
	fi
done

# ユーザー reader / writer / admin。各自に同名ロールを1つ。パスワードはランダムで .passwords に。
: > "$PASSWORDS"
for u in reader writer admin; do
	uid=$(api "$R/users?username=$u&exact=true" | jq -r '.[0].id // empty')
	if [ -z "$uid" ]; then
		api -o /dev/null -d "$(jq -cn --arg n "$u" '{username:$n,enabled:true,email:($n+"@example.com"),emailVerified:true,firstName:($n|ascii_upcase[0:1])+($n[1:]),lastName:"User",requiredActions:[]}')" \
			"$R/users"
		uid=$(api "$R/users?username=$u&exact=true" | jq -r '.[0].id')
	fi
	# プロフィールを埋め、required action を空に（"Account is not fully set up" を防ぐ）。
	api -o /dev/null -X PUT -d "$(jq -cn --arg n "$u" '{enabled:true,email:($n+"@example.com"),emailVerified:true,firstName:($n|ascii_upcase[0:1])+($n[1:]),lastName:"User",requiredActions:[]}')" "$R/users/$uid"
	# パスワードはランダムで .passwords に。
	PASS=$(openssl rand -hex 8)
	api -o /dev/null -X PUT -d "$(jq -cn --arg p "$PASS" '{type:"password",value:$p,temporary:false}')" "$R/users/$uid/reset-password"
	# 同名ロールを割り当て。
	role_json=$(api "$R/roles/$u")
	rid=$(echo "$role_json" | jq -r .id)
	api -o /dev/null -d "[{\"id\":\"$rid\",\"name\":\"$u\"}]" "$R/users/$uid/role-mappings/realm" || true
	echo "$u=$PASS" >> "$PASSWORDS"
done

# 手元用の public クライアント cli（パスワード grant）。
ensure_client() {
	cid=$(echo "$1" | jq -r .clientId)
	if [ -z "$(api "$R/clients?clientId=$cid" | jq -r '.[0].id // empty')" ]; then
		api -o /dev/null -d "$1" "$R/clients"
	fi
}
ensure_client '{"clientId":"cli","publicClient":true,"directAccessGrantsEnabled":true,"standardFlowEnabled":false}'

# MCP の aud 検証用に、全トークンへ aud=mcp-server を足す client scope。
ensure_scope() {
	sid=$(api "$R/client-scopes" | jq -r --arg n "$1" '.[] | select(.name==$n) | .id')
	if [ -z "$sid" ]; then
		api -o /dev/null -d "{\"name\":\"$1\",\"protocol\":\"openid-connect\",\"attributes\":{\"include.in.token.scope\":\"false\",\"display.on.consent.screen\":\"false\"}}" "$R/client-scopes"
		sid=$(api "$R/client-scopes" | jq -r --arg n "$1" '.[] | select(.name==$n) | .id')
	fi
	echo "$sid"
}
MCP_AUD_SID=$(ensure_scope mcp-audience)
existing=$(api "$R/client-scopes/$MCP_AUD_SID/protocol-mappers/models" | jq -r '.[] | select(.name=="audience") | .id')
[ -n "$existing" ] && api -o /dev/null -X DELETE "$R/client-scopes/$MCP_AUD_SID/protocol-mappers/models/$existing"
# included.custom.audience はリテラル文字列を aud に足す（mcp-server という client は作らないので client.audience ではなく custom）。
api -o /dev/null -d '{"name":"audience","protocol":"openid-connect","protocolMapper":"oidc-audience-mapper","config":{"included.custom.audience":"mcp-server","access.token.claim":"true","id.token.claim":"false"}}' \
	"$R/client-scopes/$MCP_AUD_SID/protocol-mappers/models"
api -o /dev/null -X PUT "$R/default-default-client-scopes/$MCP_AUD_SID"
CLI_CID=$(api "$R/clients?clientId=cli" | jq -r '.[0].id')
api -o /dev/null -X PUT "$R/clients/$CLI_CID/default-client-scopes/$MCP_AUD_SID"

echo "realm「${REALM}」の準備ができました。"
echo "  ユーザー（＝ロール）:"
sed 's/^/    /; s/=/ ／ パスワード /' "$PASSWORDS"
