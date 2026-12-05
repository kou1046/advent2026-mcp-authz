#!/bin/sh
# CIMD の client policy（profile と policy）を入れ直す。何度流しても同じ状態になる。
#   $1  許可ドメイン（JSON 配列。例 '["claude.ai"]'）
#   $2  http スキームを許すか（"true"/"false"。本番は false）
#   $3  許す URI スキーム（JSON 配列。例 '["https"]'）
# profile の executor「client-id-metadata-document」と policy の condition「client-id-uri」。
# どちらの許可ドメインが空でも全拒否になるので、両方に同じリストを入れる。
set -eu

KC=${KC:-http://127.0.0.1:8180}
REALM=mcp
ALLOW=${1:?許可ドメイン(JSON配列)}
ALLOW_HTTP=${2:-false}
SCHEMES=${3:-'["https"]'}

admin_token() {
	curl -sf -d client_id=admin-cli -d username=admin -d password=admin -d grant_type=password \
		"$KC/realms/master/protocol/openid-connect/token" | jq -re .access_token
}
api() { curl -sf -H "Authorization: Bearer $(admin_token)" -H 'Content-Type: application/json' "$@"; }

# profile：URL 形式の client_id を取りに行き、文書をメタデータに使う executor。
PROFILES=$(jq -cn --argjson allow "$ALLOW" --argjson http "$ALLOW_HTTP" '{
	profiles: [{
		name: "cimd",
		description: "CIMD を受け付ける",
		executors: [{
			executor: "client-id-metadata-document",
			configuration: {
				"cimd-allow-http-scheme": $http,
				"cimd-allow-permitted-domains": $allow,
				"cimd-restrict-same-domain": true
			}
		}]
	}]
}')
api -o /dev/null -X PUT -d "$PROFILES" "$KC/admin/realms/$REALM/client-policies/profiles"

# policy：client_id が URL のときだけ profile を適用する condition。
POLICIES=$(jq -cn --argjson allow "$ALLOW" --argjson schemes "$SCHEMES" '{
	policies: [{
		name: "cimd",
		description: "URL 形式の client_id に CIMD を適用",
		enabled: true,
		conditions: [{
			condition: "client-id-uri",
			configuration: {
				"client-id-uri-scheme": $schemes,
				"client-id-uri-allow-permitted-domains": $allow
			}
		}],
		profiles: ["cimd"]
	}]
}')
api -o /dev/null -X PUT -d "$POLICIES" "$KC/admin/realms/$REALM/client-policies/policies"
