#!/bin/sh
# envoy.yaml.tmpl を env で埋めて /etc/envoy/envoy.yaml にし、Envoy を起動する。
# Terraform がタスク定義で渡す env：ISSUER_URL JWKS_URI AUD RESOURCE_METADATA
# 以下の2つは、それらから導出する（Terraform 側で用意しなくてよい）：
#   COGNITO_HOST          … JWKS クラスタの宛先ホスト。JWKS_URI のホスト部。
#   RESOURCE_METADATA_URL … 401 の WWW-Authenticate が指す discovery の URL。AUD のオリジン + 既定パス。
set -eu

TMPL="/etc/envoy/envoy.yaml.tmpl"
OUT="/etc/envoy/envoy.yaml"

# https://host/path... の host 部だけ取り出す。
host_of() {
	# scheme を剥がし、最初の / より前を返す。
	echo "$1" | sed -e 's#^[a-zA-Z][a-zA-Z0-9+.-]*://##' -e 's#/.*$##'
}
# https://host/path... の origin（scheme://host）だけ取り出す。
origin_of() {
	echo "$1" | sed -e 's#\(^[a-zA-Z][a-zA-Z0-9+.-]*://[^/]*\).*#\1#'
}

export COGNITO_HOST="$(host_of "$JWKS_URI")"
export RESOURCE_METADATA_URL="$(origin_of "$AUD")/.well-known/oauth-protected-resource"

# 埋める変数名だけを対象にする（envsubst に列挙を渡し、関係ない $ を温存）。
VARS='${ISSUER_URL} ${JWKS_URI} ${AUD} ${RESOURCE_METADATA} ${RESOURCE_METADATA_URL} ${COGNITO_HOST}'

envsubst "$VARS" < "$TMPL" > "$OUT"

echo "[entrypoint] wrote $OUT (issuer=$ISSUER_URL aud=$AUD)"
exec /usr/local/bin/envoy -c "$OUT" --service-cluster envoy
