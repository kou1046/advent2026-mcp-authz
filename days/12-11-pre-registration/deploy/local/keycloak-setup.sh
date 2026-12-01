#!/bin/sh
# Keycloak に realm「mcp」を作り、claude.ai 用のクライアントを静的登録（手で1つ作る）する。jq と openssl を使う。
# 開発モードの Keycloak はコンテナを作り直すと中身が消えるので、立ち上げるたびに流す。
#
#   WILDCARD  空＝redirect_uri は claude.ai の戻り先だけ（完全一致）。値あり＝https://*（どこへでも返す。サボった状態）
#   MCP_URL   アクセストークンの aud に入れる MCP サーバーの URL（make tunnel が渡す）
set -eu

KC=${KC:-http://127.0.0.1:8180}
REALM=mcp
CLIENT=claude-ai
REDIRECT_EXACT=https://claude.ai/api/mcp/auth_callback
REDIRECT_WILDCARD='https://*'
PASSWORDS=${PASSWORDS:-$(dirname "$0")/../../.passwords}

echo "Keycloak の起動を待っています…"
until curl -sf -o /dev/null "$KC/realms/master"; do sleep 2; done

# 管理者のトークンは1分で切れるので、管理 API を呼ぶたびに取り直す。
admin_token() {
	curl -sf -d client_id=admin-cli -d username=admin -d password=admin -d grant_type=password \
		"$KC/realms/master/protocol/openid-connect/token" | jq -re .access_token
}
api() { curl -sf -H "Authorization: Bearer $(admin_token)" -H 'Content-Type: application/json' "$@"; }
# 起動した直後は、管理 API がまだ応えないことがあるので、応えるまで待つ。
until api -o /dev/null "$KC/admin/realms/master"; do sleep 2; done

# 管理画面は master realm でログインするが、master realm は外に出していない。
# master realm だけ、外から見える URL を手元の URL にして、管理画面を手元から使えるようにする。
api -o /dev/null -X PUT -d "{\"attributes\":{\"frontendUrl\":\"$KC\"}}" "$KC/admin/realms/master"

# realm とユーザー。ログイン画面はトンネルで外に出るので、パスワードは起動のたびにランダムに作る。
if ! api -o /dev/null "$KC/admin/realms/$REALM"; then
	# 起動した直後は、realm の作成が失敗することがあるので、できるまで繰り返す。
	until api -o /dev/null -d "{\"realm\":\"$REALM\",\"enabled\":true}" "$KC/admin/realms" || api -o /dev/null "$KC/admin/realms/$REALM"; do sleep 2; done
	PASS=$(openssl rand -hex 8)
	api -o /dev/null -d "$(jq -cn --arg p "$PASS" '{username:"alice",enabled:true,email:"alice@example.com",emailVerified:true,firstName:"Alice",lastName:"Example",credentials:[{type:"password",value:$p,temporary:false}]}')" \
		"$KC/admin/realms/$REALM/users"
	echo "alice=$PASS" > "$PASSWORDS"
fi

# DCR の窓口を閉じる（静的登録なので、claude.ai に自分で登録させない）。
# 認証なしの DCR は「Trusted Hosts」のポリシーが止めている。信じるホストを空にして、送り元も必ず確かめさせる。
POLICY=$(api "$KC/admin/realms/$REALM/components?type=org.keycloak.services.clientregistration.policy.ClientRegistrationPolicy&name=Trusted%20Hosts")
ANON=$(echo "$POLICY" | jq -c '.[] | select(.subType=="anonymous")')
ID=$(echo "$ANON" | jq -r .id)
api -o /dev/null -X PUT -d "$(echo "$ANON" | jq -c '
	.config["host-sending-registration-request-must-match"] = ["true"]
	| .config["trusted-hosts"] = []
	| .config["client-uris-must-match"] = ["true"]')" \
	"$KC/admin/realms/$REALM/components/$ID"

# アクセストークンの aud に、MCP サーバーの URL を入れる（12/6 と同じ）。
# realm の既定のクライアントスコープに置くので、このあと作るクライアントにも付く。
MCP_URL=${MCP_URL:-http://127.0.0.1:8080/mcp}
SCOPE=mcp-audience
SCOPE_ID=$(api "$KC/admin/realms/$REALM/client-scopes" | jq -r --arg n "$SCOPE" '.[] | select(.name==$n) | .id')
if [ -z "$SCOPE_ID" ]; then
	api -o /dev/null -d "{\"name\":\"$SCOPE\",\"protocol\":\"openid-connect\",\"attributes\":{\"include.in.token.scope\":\"false\",\"display.on.consent.screen\":\"false\"}}" \
		"$KC/admin/realms/$REALM/client-scopes"
	SCOPE_ID=$(api "$KC/admin/realms/$REALM/client-scopes" | jq -r --arg n "$SCOPE" '.[] | select(.name==$n) | .id')
	api -o /dev/null -X PUT "$KC/admin/realms/$REALM/default-default-client-scopes/$SCOPE_ID"
fi
# マッパーは、URL が変わるたびに作り直す。
for M in $(api "$KC/admin/realms/$REALM/client-scopes/$SCOPE_ID/protocol-mappers/models" | jq -r '.[].id'); do
	api -o /dev/null -X DELETE "$KC/admin/realms/$REALM/client-scopes/$SCOPE_ID/protocol-mappers/models/$M"
done
api -o /dev/null -d "{\"name\":\"audience\",\"protocol\":\"openid-connect\",\"protocolMapper\":\"oidc-audience-mapper\",\"config\":{\"included.custom.audience\":\"$MCP_URL\",\"access.token.claim\":\"true\",\"id.token.claim\":\"false\"}}" \
	"$KC/admin/realms/$REALM/client-scopes/$SCOPE_ID/protocol-mappers/models"

# claude.ai 用のクライアントを、手で1つ作る（静的登録）。
# public client（シークレットなし）、PKCE は S256 を必須。戻り先は WILDCARD で切り替える。
if [ -n "${WILDCARD:-}" ]; then
	REDIRECTS=$(jq -cn --arg r "$REDIRECT_WILDCARD" '[$r]')
	NOTE="ワイルドカード（${REDIRECT_WILDCARD}。どこへでも返す）"
else
	REDIRECTS=$(jq -cn --arg r "$REDIRECT_EXACT" '[$r]')
	NOTE="完全一致（${REDIRECT_EXACT}）"
fi
CLIENT_JSON=$(jq -cn --arg c "$CLIENT" --argjson r "$REDIRECTS" '{
	clientId: $c,
	name: "claude.ai（静的登録）",
	enabled: true,
	publicClient: true,
	standardFlowEnabled: true,
	directAccessGrantsEnabled: false,
	redirectUris: $r,
	attributes: {"pkce.code.challenge.method": "S256"}
}')
CID=$(api "$KC/admin/realms/$REALM/clients?clientId=$CLIENT" | jq -r '.[0].id // empty')
if [ -z "$CID" ]; then
	api -o /dev/null -d "$CLIENT_JSON" "$KC/admin/realms/$REALM/clients"
else
	api -o /dev/null -X PUT -d "$CLIENT_JSON" "$KC/admin/realms/$REALM/clients/$CID"
fi

# claude.ai は、メタデータの scopes_supported に並んだスコープを、ぜんぶまとめて頼んでくる。
# クライアントに付いていないスコープ（service_account など）が混じると、Keycloak は「scope が正しくない」と断る。
# DCR のときは登録のポリシーで通していた。静的登録では、提供者がクライアントに付けておく（optional で足す）。
CID=$(api "$KC/admin/realms/$REALM/clients?clientId=$CLIENT" | jq -r '.[0].id')
HAVE=$( { api "$KC/admin/realms/$REALM/clients/$CID/default-client-scopes"; api "$KC/admin/realms/$REALM/clients/$CID/optional-client-scopes"; } | jq -r '.[].name')
for S in $(curl -sf "$KC/realms/$REALM/.well-known/openid-configuration" | jq -r '.scopes_supported[]'); do
	[ "$S" = openid ] && continue
	echo "$HAVE" | grep -qx "$S" && continue
	SID=$(api "$KC/admin/realms/$REALM/client-scopes" | jq -r --arg n "$S" '.[] | select(.name==$n) | .id')
	[ -n "$SID" ] && api -o /dev/null -X PUT "$KC/admin/realms/$REALM/clients/$CID/optional-client-scopes/$SID"
done

echo "realm「${REALM}」の準備ができました"
echo "  client_id: ${CLIENT}（claude.ai の「独自の OAuth クライアント」に入れる）"
echo "  redirect_uri: ${NOTE}"
echo "  DCR の窓口: 閉じている"
echo "  ユーザー: $(cat "$PASSWORDS" | sed 's/=/ ／ パスワード /')"
echo "  aud: ${MCP_URL}"
