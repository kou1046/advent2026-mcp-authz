#!/bin/sh
# 認可の入口（/auth）を、claude-ai の client_id で、戻り先だけ変えて叩く。
# 登録した戻り先（claude.ai）と、よその戻り先（攻撃者のつもり）で、Keycloak が通すか弾くかを見る。
# 通ったら、そのまま alice でログインして、認可コードがどこへ返されるか（Location）まで見る。
set -eu

KC=${KC:-http://127.0.0.1:8180}
EVIL=${EVIL:-https://attacker.example/callback}
PASS=$(sed -n 's/^alice=//p' "$(dirname "$0")/../../.passwords")
# PKCE の code_challenge（中身はダミー。S256 必須なので形だけ合わせる）
CHALLENGE=E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM
JAR=$(mktemp)
trap 'rm -f "$JAR"' EXIT

probe() { # 見出し 戻り先
	rm -f "$JAR"
	url="$KC/realms/mcp/protocol/openid-connect/auth?client_id=claude-ai&response_type=code&scope=openid&state=probe&code_challenge=$CHALLENGE&code_challenge_method=S256&redirect_uri=$(jq -rn --arg u "$2" '$u|@uri')"
	page=$(curl -s -c "$JAR" -b "$JAR" -w '\n%{http_code}' "$url")
	code=$(echo "$page" | tail -1)
	echo "--- $1"
	if echo "$page" | grep -q 'Invalid parameter: redirect_uri'; then
		echo "  入口: $code 弾かれた（Invalid parameter: redirect_uri）。ログイン画面も出ない"
		return
	fi
	echo "  入口: $code 通った（ログイン画面が出る）"
	# alice でログインする（ログイン画面のフォームの送り先に、ユーザー名とパスワードを送る）
	# トンネルを立てていると、フォームの送り先は外から見える URL になる。手元の Keycloak に向け直す（クッキーを合わせるため）。
	action=$(echo "$page" | grep -o 'action="[^"]*"' | head -1 | sed 's/^action="//; s/"$//; s/&amp;/\&/g' | sed "s#^https\{0,1\}://[^/]*#$KC#")
	loc=$(curl -s -c "$JAR" -b "$JAR" -o /dev/null -w '%{redirect_url}' \
		--data-urlencode username=alice --data-urlencode "password=$PASS" "$action")
	# 返し先の URL をそのまま出す（認可コードは1回きり・寿命も短いので、伏せない）
	echo "  ログイン後: 認可コードの返し先 →"
	echo "    ${loc}"
}

probe "claude.ai の戻り先" "https://claude.ai/api/mcp/auth_callback"
probe "よその戻り先（${EVIL}）" "$EVIL"
