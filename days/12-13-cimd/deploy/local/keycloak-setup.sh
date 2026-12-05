#!/bin/sh
# Keycloak に realm「mcp」を作り、CIMD（Client ID Metadata Document）を受け付けるようにする。
# CIMD は 26.6 の experimental 機能（compose で --features=cimd）。設定は client policy で入れる。
#   - profile：executor「client-id-metadata-document」。URL 形式の client_id を取りに行って、文書をメタデータに使う。
#   - policy ：condition「client-id-uri」。client_id が URL のときだけ、この profile を適用する。
# どちらにも「許可ドメイン（Trusted domains）」がある。空なら全拒否。CIMD は IP では絞らず、ドメインの許可リストで門を絞る。
# ここでは、攻撃が通る「広めの許可リスト」を既定にする（攻撃者のドメインも内部サービスも入れておく）。make defend で締める。
# 開発モードの Keycloak はコンテナを作り直すと中身が消えるので、立ち上げるたびに流す。
#
#   MCP_URL   アクセストークンの aud に入れる MCP サーバーの URL
set -eu

KC=${KC:-http://127.0.0.1:8180}
REALM=mcp
PASSWORDS=${PASSWORDS:-$(dirname "$0")/../../.passwords}
# 許可ドメイン。「知らない相手も受けたい」で、攻撃者のドメイン *.evil.example を丸ごと信頼した状態を再現する。
#   claude.ai はロゴ(logo_uri)のホスト。内部サービス（internal）は入れない――
#   攻撃者が許可済みの secret.evil.example を内部 IP に解決させるのが、CIMD の SSRF の肝だから。
ALLOW='["*.evil.example"]'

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

# アクセストークンの aud に MCP サーバーの URL を入れる（Day 6 と同じ）。realm の既定スコープに置く。
MCP_URL=${MCP_URL:-http://127.0.0.1:8080/mcp}
SCOPE=mcp-audience
SCOPE_ID=$(api "$KC/admin/realms/$REALM/client-scopes" | jq -r --arg n "$SCOPE" '.[] | select(.name==$n) | .id')
if [ -z "$SCOPE_ID" ]; then
	api -o /dev/null -d "{\"name\":\"$SCOPE\",\"protocol\":\"openid-connect\",\"attributes\":{\"include.in.token.scope\":\"false\",\"display.on.consent.screen\":\"false\"}}" \
		"$KC/admin/realms/$REALM/client-scopes"
	SCOPE_ID=$(api "$KC/admin/realms/$REALM/client-scopes" | jq -r --arg n "$SCOPE" '.[] | select(.name==$n) | .id')
	api -o /dev/null -X PUT "$KC/admin/realms/$REALM/default-default-client-scopes/$SCOPE_ID"
fi
for M in $(api "$KC/admin/realms/$REALM/client-scopes/$SCOPE_ID/protocol-mappers/models" | jq -r '.[].id'); do
	api -o /dev/null -X DELETE "$KC/admin/realms/$REALM/client-scopes/$SCOPE_ID/protocol-mappers/models/$M"
done
api -o /dev/null -d "{\"name\":\"audience\",\"protocol\":\"openid-connect\",\"protocolMapper\":\"oidc-audience-mapper\",\"config\":{\"included.custom.audience\":\"$MCP_URL\",\"access.token.claim\":\"true\",\"id.token.claim\":\"false\"}}" \
	"$KC/admin/realms/$REALM/client-scopes/$SCOPE_ID/protocol-mappers/models"

# CIMD の client policy を入れる（profile と policy）。許可ドメインは広め。
sh "$(dirname "$0")/cimd-policy.sh" "$ALLOW" "true" '["http","https"]'

echo "realm「${REALM}」の準備ができました（CIMD 受け付け・許可ドメインは広め）"
echo "  許可ドメイン: $ALLOW"
echo "  ユーザー: $(cat "$PASSWORDS" | sed 's/=/ ／ パスワード /')"
echo "  aud: ${MCP_URL}"
