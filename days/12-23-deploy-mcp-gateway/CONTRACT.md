# Day 23 実装コントラクト（Go と Terraform が従う共有仕様）

Day 20（`days/12-20-build-mcp-gateway`）を AWS に出す。手を動かさず図にした Day 22 を実機化する回。
この文書は、Go のコードと Terraform が食い違わないための「決め」の一覧。apply はしない（ユーザーが最後に行う）。

## 全体像

```
claude.ai → ALB(443, ACM) → Envoy(10000) → 集約サーバー(9400) → MCP notes(9500) / MCP tasks(9500)
                                     └─(ext_authz)→ アダプタ(9200) → Verified Permissions(IsAuthorized)
各部品 → OTLP → OTel コレクター(4317) → Honeycomb
Cognito：issuer / JWKS / ログイン / 登録 / token exchange（VPC の外、NAT 経由）
```

- ネットワーク：VPC（10.0.0.0/16）、public サブネット×2（ALB・NAT）、private サブネット×2（ECS タスク）。NAT は1台（コスト）。
- 名前解決：ECS Service Connect。サービス名は下表の「SC 名」。
- 入口の URL（canonical / aud / resource）：`https://<subdomain>.<domain>/mcp`（既定 `https://mcp.<domain>/mcp`）。
- データは**オンメモリ**（notes / tasks を各 MCP がメモリに持つ。永続化しない）。

## サービスとポート

| サービス | SC 名 | ポート | 中身 | イメージ |
| --- | --- | --- | --- | --- |
| Envoy | `envoy` | 10000（ingress）/ 9901（admin） | 検証＋PEP＋discovery static | `envoyproxy/envoy:v1.31-latest` ＋ 設定注入 |
| アダプタ | `adapter` | 9200 | ext_authz → AVP IsAuthorized | 自作 Go（最小） |
| 集約サーバー | `aggregator` | 9400 | tools 集約＋Cognito 交換 | 自作 Go（最小） |
| MCP notes（A） | `mcp-a` | 9500 | list_notes / read_note | 自作 Go（最小、MCP_KIND=notes） |
| MCP tasks（B） | `mcp-b` | 9500 | list_tasks / add_task | 自作 Go（最小、MCP_KIND=tasks） |
| OTel コレクター | `collector` | 4317（OTLP gRPC）/ 4318（HTTP） | OTLP 受け → Honeycomb | `otel/opentelemetry-collector-contrib` ＋ config 注入 |

- 最小イメージ：Go はマルチステージ（`golang:1.26.5` でビルド → `gcr.io/distroless/static-debian12:nonroot`、`CGO_ENABLED=0`、バイナリのみ）。1つの Dockerfile を `--build-arg CMD=<adapter|aggregator|mcp>` で使い回す（Day 20 の `go.Dockerfile` 流儀）。

## tool と認可

- notes（`mcp-a`）：`list_notes`（一覧）, `read_note`（1件）。aud = `mcp-a`。
- tasks（`mcp-b`）：`list_tasks`（一覧）, `add_task`（追加）。aud = `mcp-b`。
- 集約サーバーが接頭辞を付ける：`a__list_notes` `a__read_note` `b__list_tasks` `b__add_task`。
- ユーザー：`alice`（全部 OK）, `bob`（`b__add_task` だけ不許可、他は OK）。
- 各 tool の結果に、受け取ったトークンの `aud` と `sub` を添える（Day 20 と同じ、aud 付け替えの確認用）。

## Cognito（Terraform で作る）

- ユーザープール1つ。Hosted UI ドメイン（prefix はランダム or `advent-mcp-gw-<rand>`）。
- resource server（識別子＝aud 値）：
  - `gateway`：識別子 = `https://<subdomain>.<domain>/mcp`、scope `invoke`。claude.ai が `resource` に送る値＝これ。Envoy の期待 aud＝これ。
  - `mcp-a`：識別子 = `mcp-a`、scope `invoke`。交換後の aud。
  - `mcp-b`：識別子 = `mcp-b`、scope `invoke`。交換後の aud。
- アプリクライアント：
  - `claude`：confidential（secret 生成）、auth code ＋ PKCE、callback = `https://claude.ai/api/mcp/auth_callback`、許可スコープ = gateway/invoke＋openid。→ client_id / secret を output（claude.ai に手入力）。
  - `aggregator`：confidential（secret 生成）、token exchange を許可。交換で mcp-a / mcp-b 宛てを取る。→ id/secret は SSM に入れて aggregator タスクが読む。
- ユーザー：`alice` `bob`。パスワードは `random_password` で生成し permanent 設定、output（sensitive）。`cognito:username` が alice/bob（Cedar の principal に使う）。
- token exchange：Essentials/Plus プラン必要。grant `urn:ietf:params:oauth:grant-type:token-exchange`。
- issuer = `https://cognito-idp.<region>.amazonaws.com/<pool_id>`、JWKS = issuer + `/.well-known/jwks.json`。

## Verified Permissions（Terraform で作る）

- policy store 1つ（validation モード STRICT、スキーマ付き）。
- スキーマ namespace `MCP`：
  - entity `User`（principal）
  - entity `Tool`（resource）
  - action `CallTool`（principal: User, resource: Tool）
- ポリシー：
  - `permit (principal, action == MCP::Action::"CallTool", resource);`
  - `forbid (principal == MCP::User::"bob", action == MCP::Action::"CallTool", resource == MCP::Tool::"b__add_task");`
- アダプタが呼ぶ `IsAuthorized`：principal `MCP::User::"<cognito:username>"`、action `MCP::Action::"CallTool"`、resource `MCP::Tool::"<接頭辞つき tool 名>"`。entities は空でよい（属性未使用）。

## HTTP API と OpenAPI

- OpenAPI（`api/adapter.yaml`）＋ `oapi-codegen` で型/サーバー stub を生成するのは **アダプタ**：
  - `POST /ext_authz`（と `/ext_authz/*`）：Envoy ext_authz が元リクエスト（MCP JSON-RPC body）＋ヘッダ `x-mcp-user` を転送。body から `method` と `params.name` を読み、`tools/call` のときだけ接頭辞つき tool 名で IsAuthorized。許可 200 / 拒否 403。
  - `GET /healthz`：200。
- discovery メタデータ（`/.well-known/oauth-protected-resource`）と 401 `WWW-Authenticate` は **Envoy の static response**（Go で持たない）。resource metadata は `{ "resource": "https://<subdomain>.<domain>/mcp", "authorization_servers": ["<cognito issuer>"] }`。
- MCP の口（aggregator・mcp-a/b の `/mcp`）は **JSON-RPC**（MCP プロトコル）。OpenAPI には載せない。

## Envoy 設定（テンプレ＋envsubst で注入）

`deploy/envoy/envoy.yaml.tmpl` を、起動時に env で差し込む（entrypoint で envsubst）。差し込む env：
- `ISSUER_URL`（Cognito issuer）, `JWKS_URI`, `AUD`（= gateway の URL）
- jwt_authn：issuer=ISSUER_URL、audiences=[AUD]、remote_jwks=JWKS_URI、`claim_to_headers: cognito:username → x-mcp-user`、forward=true。
- ext_authz：HTTP、`adapter:9200`、path_prefix `/ext_authz`、with_request_body（64KB）、failure_mode_allow=false、allowed_headers に `x-mcp-user`・`content-type`。
- route：`/.well-known/oauth-protected-resource` は direct_response（上の JSON）、`/` は aggregator へ。トークン無しは 401＋`WWW-Authenticate: Bearer resource_metadata=...`。
- cluster：aggregator(9400), adapter(9200), cognito JWKS（JWKS_URI のホスト、TLS）。
- OTel トレーサー：OTLP を `collector:4317` に。

## 各タスクの環境変数（Terraform がタスク定義で流す。ユーザーは触らない）

- Envoy：`ISSUER_URL` `JWKS_URI` `AUD` `RESOURCE_METADATA`（JSON）、OTel 関連。
- adapter：`ADDR=:9200` `AVP_POLICY_STORE_ID` `AWS_REGION`、`OTEL_EXPORTER_OTLP_ENDPOINT=http://collector:4318` `OTEL_SERVICE_NAME=adapter`。
- aggregator：`ADDR=:9400` `BACKENDS=a,http://mcp-a:9500/mcp,mcp-a;b,http://mcp-b:9500/mcp,mcp-b` `COGNITO_TOKEN_URL=https://<domain>.auth.<region>.amazoncognito.com/oauth2/token` `COGNITO_CLIENT_ID`（aggregator）`COGNITO_CLIENT_SECRET`（SSM 参照）、OTel。
- mcp-a：`ADDR=:9500` `MCP_KIND=notes` `MCP_AUD=mcp-a` `ISS=<cognito issuer>` `MCP_NAME=A`、OTel（`OTEL_SERVICE_NAME=mcp-a`）。
- mcp-b：同上で `MCP_KIND=tasks` `MCP_AUD=mcp-b` `MCP_NAME=B`、`OTEL_SERVICE_NAME=mcp-b`。
- collector：Honeycomb の API キー（SSM 参照）、exporter 設定（config ファイル）。

## .envrc（ユーザーが用意するのはこれだけ）

```
export CLOUDFLARE_API_TOKEN=...      # Zone 読み取り・DNS 編集
export TF_VAR_domain=iwachan.dev     # Cloudflare のドメイン
export TF_VAR_honeycomb_api_key=...  # Honeycomb ingest キー
# 任意： export TF_VAR_subdomain=mcp / export TF_VAR_region=ap-northeast-1
# AWS 資格はここに書かない（各自のシェルの AWS_PROFILE 等）
```

## Terraform ファイル（AWS サービスごとに分ける）

`terraform/` に：`providers.tf` `variables.tf` `locals.tf` `vpc.tf` `security_group.tf` `acm.tf` `alb.tf` `ecr.tf` `ecs.tf`（cluster/service connect/タスク定義/サービス）`cognito.tf` `verified_permissions.tf` `iam.tf` `ssm.tf`（secret）`cloudflare.tf`（DNS）`outputs.tf`。`.envrc.template` は day ルート。
表現できる infra は極力 Terraform で（手作業ステップを残さない）。Honeycomb キー・Cognito secret は SSM Parameter Store（SecureString）に入れ、タスク定義の `secrets` で参照。

## 秘密・認証の線（図と一致）

- ALB SG：インターネットから 443。
- Envoy SG：ALB SG からのみ 10000。
- aggregator / adapter SG：Envoy SG からのみ。
- mcp-a/b SG：aggregator SG からのみ。
- collector SG：envoy/adapter/aggregator/mcp SG から 4317/4318。
- 外向き（Cognito・AVP・Honeycomb）：NAT 経由。adapter → AVP は IAM タスクロール（`verifiedpermissions:IsAuthorized`）。aggregator → Cognito は client id/secret。
