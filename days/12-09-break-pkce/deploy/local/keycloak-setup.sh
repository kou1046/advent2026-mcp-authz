#!/bin/sh
# Keycloak に realm を1つ作り、擬似クライアント（public client）を最初から登録する。jq を使う。
#   realm memo：ユーザーは alice（被害者）と mallory（攻撃者）の2人。
#   client memo-client：public client、認可コードフロー。
#
# 12/9 は、ログインの流れを壊して試すのが主役。そのため2つの守りを、環境変数で切り替えられるようにする。
#   WILDCARD        空＝redirect_uri は完全一致だけ。値あり＝ワイルドカード（別ホストの行き先）も登録する
#   PKCE_REQUIRED   空＝PKCE を必須にしない。値あり＝S256 を必須にする
# 開発モードの Keycloak はコンテナを作り直すと中身が消えるので、立ち上げるたびに流す。
set -eu

KC=${KC:-http://127.0.0.1:8180}
REALM=${REALM:-memo}
CLIENT_ID=${CLIENT_ID:-memo-client}
# 擬似クライアントの正しい戻り先（完全一致で登録する値）。
REDIRECT_EXACT=${REDIRECT_EXACT:-http://app.localhost:3000/callback}
# WILDCARD のときに足す、ゆるい登録。既定は「どこでも」。別ホストまで通るかを試すための値。
REDIRECT_WILDCARD=${REDIRECT_WILDCARD:-http://*}
# アクセストークンの aud に入れる、MCP サーバーの URL（コンテナ間で見える URL）。
MCP_URL=${MCP_URL:-http://mcp:8080/mcp}
# メモの中身を伏せないので、パスワードは流すたびにランダムに作る。ここに書き出す（.gitignore 済み）。
PASSWORDS=${PASSWORDS:-$(dirname "$0")/../../.passwords}

echo "Keycloak の起動を待っています…"
until curl -sf -o /dev/null "$KC/realms/master"; do sleep 2; done

admin_token() {
	curl -sf -d client_id=admin-cli -d username=admin -d password=admin -d grant_type=password \
		"$KC/realms/master/protocol/openid-connect/token" | jq -re .access_token
}
api() { curl -sf -H "Authorization: Bearer $(admin_token)" -H 'Content-Type: application/json' "$@"; }
until api -o /dev/null "$KC/admin/realms/master"; do sleep 2; done

# realm を作る（なければ）。
if ! api -o /dev/null "$KC/admin/realms/$REALM"; then
	until api -o /dev/null -d "{\"realm\":\"$REALM\",\"enabled\":true}" "$KC/admin/realms" || api -o /dev/null "$KC/admin/realms/$REALM"; do sleep 2; done
fi

# 認可コードの寿命（accessCodeLifespan）を 600 秒に延ばす。既定は 60 秒で、
# 手で試したりスクショを撮ったりしている間に期限切れ（invalid_grant: Code not valid）になりやすいため。
api -o /dev/null -X PUT -d '{"accessCodeLifespan":600}' "$KC/admin/realms/$REALM"

# redirect_uris と PKCE の設定を、環境変数から組み立てる。
if [ -n "${WILDCARD:-}" ]; then
	REDIRECTS=$(jq -cn --arg a "$REDIRECT_EXACT" --arg b "$REDIRECT_WILDCARD" '[$a,$b]')
	REDIRECT_NOTE="完全一致 ＋ ワイルドカード（${REDIRECT_WILDCARD}）"
else
	REDIRECTS=$(jq -cn --arg a "$REDIRECT_EXACT" '[$a]')
	REDIRECT_NOTE="完全一致のみ（${REDIRECT_EXACT}）"
fi
if [ -n "${PKCE_REQUIRED:-}" ]; then
	PKCE_METHOD=S256
	PKCE_NOTE="必須（S256）"
else
	PKCE_METHOD=""
	PKCE_NOTE="必須にしない"
fi

# ログアウト後の戻り先（メモ帳のトップ）。RP-initiated logout の post_logout_redirect_uri に使う。
HOME_URL=${REDIRECT_EXACT%/callback}
POST_LOGOUT="$HOME_URL##$HOME_URL/*"

CLIENT_BODY=$(jq -cn --arg cid "$CLIENT_ID" --argjson redirects "$REDIRECTS" --arg pkce "$PKCE_METHOD" --arg plr "$POST_LOGOUT" '{
	clientId: $cid,
	protocol: "openid-connect",
	publicClient: true,
	standardFlowEnabled: true,
	directAccessGrantsEnabled: false,
	redirectUris: $redirects,
	attributes: {"pkce.code.challenge.method": $pkce, "post.logout.redirect.uris": $plr}
}')

# クライアントを作る（なければ）。あれば、redirect_uris と PKCE を上書きする（トグルの反映）。
CID=$(api "$KC/admin/realms/$REALM/clients?clientId=$CLIENT_ID" | jq -r '.[0].id // empty')
if [ -z "$CID" ]; then
	api -o /dev/null -d "$CLIENT_BODY" "$KC/admin/realms/$REALM/clients"
	CID=$(api "$KC/admin/realms/$REALM/clients?clientId=$CLIENT_ID" | jq -r '.[0].id // empty')
else
	api -o /dev/null -X PUT -d "$CLIENT_BODY" "$KC/admin/realms/$REALM/clients/$CID"
fi

# アクセストークンの aud に、MCP サーバーの URL を入れる（12/6）。付け直し（冪等）。
for M in $(api "$KC/admin/realms/$REALM/clients/$CID/protocol-mappers/models" | jq -r '.[] | select(.name=="mcp-audience") | .id'); do
	api -o /dev/null -X DELETE "$KC/admin/realms/$REALM/clients/$CID/protocol-mappers/models/$M"
done
api -o /dev/null -d "{\"name\":\"mcp-audience\",\"protocol\":\"openid-connect\",\"protocolMapper\":\"oidc-audience-mapper\",\"config\":{\"included.custom.audience\":\"$MCP_URL\",\"access.token.claim\":\"true\",\"id.token.claim\":\"false\"}}" \
	"$KC/admin/realms/$REALM/clients/$CID/protocol-mappers/models"

# user NAME：ユーザーを作り（なければ）、パスワードをランダムに作り直す。
user_id() { api "$KC/admin/realms/$REALM/users?username=$1&exact=true" | jq -r '.[0].id // empty'; }
user() {
	name=$1
	if [ -z "$(user_id "$name")" ]; then
		api -o /dev/null -d "{\"username\":\"$name\",\"enabled\":true,\"email\":\"$name@example.com\",\"emailVerified\":true,\"firstName\":\"$name\",\"lastName\":\"Example\"}" \
			"$KC/admin/realms/$REALM/users"
	fi
	id=$(user_id "$name")
	pw=$(LC_ALL=C tr -dc 'A-Za-z0-9' </dev/urandom | head -c 16)
	api -o /dev/null -X PUT -d "{\"type\":\"password\",\"value\":\"$pw\",\"temporary\":false}" \
		"$KC/admin/realms/$REALM/users/$id/reset-password"
	echo "$REALM $name $pw" >> "$PASSWORDS"
}

: > "$PASSWORDS"
user alice
user mallory

# 管理画面を手元から使えるように、master realm の frontendUrl を手元の URL にする。
api -o /dev/null -X PUT -d "{\"attributes\":{\"frontendUrl\":\"$KC\"}}" "$KC/admin/realms/master"

echo "realm「${REALM}」の準備ができました"
echo "  client   : ${CLIENT_ID}（public client）"
echo "  redirect : $REDIRECT_NOTE"
echo "  PKCE     : $PKCE_NOTE"
echo "  aud      : $MCP_URL"
echo "ログインに使うユーザーとパスワード（${PASSWORDS} にもあります）："
sed 's/^/  /' "$PASSWORDS"
