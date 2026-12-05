#!/bin/sh
# realm「mcp」のクライアント一覧を出す（Keycloak がはじめから持っているものは除く）。
# 静的登録なら、繋ぎ直しても claude-ai の1つのまま。12/6 の DCR では、繋ぎ直すたびに増えていた。
set -eu

KC=${KC:-http://127.0.0.1:8180}
ADMIN=$(curl -sf -d client_id=admin-cli -d username=admin -d password=admin -d grant_type=password \
	"$KC/realms/master/protocol/openid-connect/token" | jq -r .access_token)
curl -sf -H "Authorization: Bearer $ADMIN" "$KC/admin/realms/mcp/clients" | jq -r '
	[.[] | select(.clientId | IN("account","account-console","admin-cli","broker","realm-management","security-admin-console","smoke") | not)]
	| "クライアントの数: \(length)", (.[] | "  \(.clientId)  redirect_uris=\(.redirectUris)")'
