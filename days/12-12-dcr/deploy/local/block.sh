#!/bin/sh
# Day 4 の登録ポリシー（Trusted Hosts）を戻して、DCR の窓口を塞ぐ。
# keycloak-setup.sh が消したポリシーを、claude.ai に縛った状態で作り直す。
#   送り元のホストは claude.ai、redirect_uris のホストも claude.ai に限る。
# これで、攻撃者が attacker.example を戻り先にした登録は 403 で弾かれる。
set -eu

KC=${KC:-http://127.0.0.1:8180}
REALM=mcp

admin_token() {
	curl -sf -d client_id=admin-cli -d username=admin -d password=admin -d grant_type=password \
		"$KC/realms/master/protocol/openid-connect/token" | jq -re .access_token
}
api() { curl -sf -H "Authorization: Bearer $(admin_token)" -H 'Content-Type: application/json' "$@"; }

# realm の内部 ID（ポリシーの parentId に要る）。
PARENT=$(api "$KC/admin/realms/$REALM" | jq -r .id)

# すでに Trusted Hosts があれば消してから作り直す（何度流しても同じ状態になるように）。
OLD=$(api "$KC/admin/realms/$REALM/components?type=org.keycloak.services.clientregistration.policy.ClientRegistrationPolicy&name=Trusted%20Hosts" \
	| jq -r '.[] | select(.subType=="anonymous") | .id')
if [ -n "$OLD" ]; then
	api -o /dev/null -X DELETE "$KC/admin/realms/$REALM/components/$OLD"
fi

api -o /dev/null -d "$(jq -cn --arg p "$PARENT" '{
	name: "Trusted Hosts",
	providerId: "trusted-hosts",
	providerType: "org.keycloak.services.clientregistration.policy.ClientRegistrationPolicy",
	parentId: $p,
	subType: "anonymous",
	config: {
		"trusted-hosts": ["claude.ai"],
		"host-sending-registration-request-must-match": ["true"],
		"client-uris-must-match": ["true"]
	}
}')" "$KC/admin/realms/$REALM/components"

echo "DCR の窓口を塞ぎました（Trusted Hosts を claude.ai に戻した）"
