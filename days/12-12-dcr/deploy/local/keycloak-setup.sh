#!/bin/sh
# Keycloak に realm「mcp」を作り、DCR の窓口を匿名で開けっ放しにする。jq と openssl を使う。
# Day 11 との違いは2つ。静的なクライアント（claude-ai）は作らない（DCR で作らせる）。
# そして、Day 4 でかけていた登録ポリシー（Trusted Hosts）を外して、誰でも・どこへでも登録できる素の状態にする。
# 開発モードの Keycloak はコンテナを作り直すと中身が消えるので、立ち上げるたびに流す。
#
#   MCP_URL   アクセストークンの aud に入れる MCP サーバーの URL（make tunnel が渡す）
set -eu

KC=${KC:-http://127.0.0.1:8180}
REALM=mcp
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

# DCR の窓口を、匿名で・どこへでも開ける（Day 4 の逆）。
# 「Trusted Hosts」のポリシーが、登録の送り元のホストと redirect_uris を claude.ai に縛っていた（Day 4）。
# これを丸ごと消す。送り元も戻り先も見なくなり、誰でも・どこへでも登録できる素の状態になる。
ID=$(api "$KC/admin/realms/$REALM/components?type=org.keycloak.services.clientregistration.policy.ClientRegistrationPolicy&name=Trusted%20Hosts" \
	| jq -r '.[] | select(.subType=="anonymous") | .id')
if [ -n "$ID" ]; then
	api -o /dev/null -X DELETE "$KC/admin/realms/$REALM/components/$ID"
fi

# 「Allowed Client Scopes」のポリシーも、登録で頼めるスコープを realm の既定に縛っている。
# claude.ai はメタデータの scopes_supported をまとめて頼んでくるので、それを登録でも頼めるようにする（Day 4 と同じ）。
SUPPORTED=$(curl -sf "$KC/realms/$REALM/.well-known/openid-configuration" | jq -c .scopes_supported)
SCOPES=$(api "$KC/admin/realms/$REALM/components?type=org.keycloak.services.clientregistration.policy.ClientRegistrationPolicy&name=Allowed%20Client%20Scopes")
ANON=$(echo "$SCOPES" | jq -c '.[] | select(.subType=="anonymous")')
ID=$(echo "$ANON" | jq -r .id)
api -o /dev/null -X PUT -d "$(echo "$ANON" | jq -c --argjson s "$SUPPORTED" '.config["allowed-client-scopes"] = $s')" \
	"$KC/admin/realms/$REALM/components/$ID"

# アクセストークンの aud に、MCP サーバーの URL を入れる（Day 6 と同じ）。
# realm の既定のクライアントスコープに置くので、DCR で作られたクライアントにも自動で付く。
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

echo "realm「${REALM}」の準備ができました"
echo "  DCR の窓口: 匿名で開けっ放し（誰でも・どこへでも登録できる）"
echo "  ユーザー: $(cat "$PASSWORDS" | sed 's/=/ ／ パスワード /')"
echo "  aud: ${MCP_URL}"
