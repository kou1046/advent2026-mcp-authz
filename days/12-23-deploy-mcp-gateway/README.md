# Day 23 — MCP gateway を AWS に出す

記事：https://qiita.com/kou1046/items/105521845734022ca7a5

Day 20 で自作した MCP gateway（Envoy ＋ 集約サーバー ＋ MCP サーバー2台）を、手を動かさず図にした Day 22 の構成どおりに AWS（ECS）へ出す回。issuer と PDP は、ローカルの自作から AWS マネージド（Cognito ／ Verified Permissions）へ置き換える。apply はしない（最後にユーザーが行う）。

共有仕様は [`CONTRACT.md`](./CONTRACT.md) にある。Go と Terraform はそれに従う。

## 構成（ざっくり）

<p align="center"><img src="../../docs/12-23-deploy-mcp-gateway/images/ecs-architecture.drawio.svg" alt="（Day 22 再掲）AWS で手組みした MCP gateway の全体構成。VPC の public / private subnet に、クライアント（Alice・Bob）→ ALB → ECS の MCP gateway（検証/PEP・翻訳アダプタ・集約サーバー）→ private subnet の MCP サーバー A・B。右に AWS Verified Permissions（PDP）と Cognito（認可サーバー）。自作は赤、マネージドは AWS 公式アイコン。" width="640"></p>

```
claude.ai → ALB(443) → Envoy(10000) → 集約サーバー(9400) → MCP notes / MCP tasks(9500)
                              └─(ext_authz)→ アダプタ(9200) → Verified Permissions
各部品 → OTLP → OTel コレクター → Honeycomb
Cognito：issuer / JWKS / ログイン / token exchange
```

- Envoy：検証（jwt_authn、Cognito の JWKS）と PEP（ext_authz → アダプタ）。設定は `envoy.yaml.tmpl` を起動時に envsubst で埋める。
- アダプタ（adapter）：Envoy の ext_authz を受け、tool 単位で Verified Permissions の `IsAuthorized` に聞く。OpenAPI（`api/adapter.yaml`）から stub を生成。
- 集約サーバー（aggregator）：2台の MCP を1台に束ね、backend ごとに Cognito の token exchange で aud を付け替える。
- MCP サーバー（mcp）：`MCP_KIND=notes|tasks` で出し分け（notes は list_notes/read_note、tasks は list_tasks/add_task）。データはオンメモリ。

## レイアウト

```
api/            OpenAPI（adapter.yaml）と生成コード（adapter.gen.go）
cmd/adapter/    ext_authz → AVP IsAuthorized
cmd/aggregator/ tools 集約 ＋ Cognito token exchange
cmd/mcp/        MCP notes / tasks（env で出し分け）
internal/jwtverify/  JWT 検証（Day 19 流用）
internal/obs/        OpenTelemetry のセットアップ
deploy/envoy/     Envoy の Dockerfile ・設定テンプレ・entrypoint
deploy/collector/ OTel コレクターの Dockerfile ・config
terraform/        Terraform（VPC / ALB / ECS / Cognito / AVP / DNS）
go.Dockerfile     Go 3サービス共通（--build-arg CMD で切替）
Makefile          build / gen / tidy / ECR push
```

## 使う

```sh
make build   # go build ./...
make gen     # OpenAPI から adapter のコードを再生成
make tidy    # go mod tidy
make apply   # infra：terraform init + apply
make deploy  # app：5イメージを build/push して ECS を引き直す（account/region は SSO から自動）
make output  # 出力（claude の client id/secret、mcp_url など）
```

## 前提

- **Cloudflare に自分のドメインが載っている**（ゾーンを管理している）。ACM の DNS 検証と、入口 `<subdomain>.<domain>` の CNAME に使う。
- AWS アカウントと **SSO プロファイル**（`aws sso login` できる）。
- Honeycomb のアカウントと **ingest キー**。
- **Docker** 起動中（イメージビルド用。ホスト（Apple Silicon）でネイティブに arm64 を建てる＝Fargate も ARM64/Graviton。buildx は不要）。

## apply（Terraform）

デプロイ（VPC・ECS・Cognito・Verified Permissions・ALB・DNS）は `terraform/` の Terraform で行う。AWS 資格は **SSO セッション**から読む（`.envrc` には書かない）。

```sh
aws sso login --profile <profile>
cp .envrc.template .envrc     # day ルートで。CLOUDFLARE_API_TOKEN / TF_VAR_domain / TF_VAR_honeycomb_api_key を埋める
direnv allow                  # または source .envrc（direnv は terraform/ でも効く）
make apply    # infra：VPC/ECS/Cognito/AVP/ALB/DNS
make deploy   # app：5イメージを build/push して ECS を引き直す
```

apply 後、Cognito の **token exchange（RFC 8693）を有効化**する（provider で表現できないため手動。`cognito.tf` の TODO 参照）。output の `claude_client_id` / `claude_client_secret` / `mcp_url` で claude.ai にコネクター登録する。

### 秘密の扱い（検証用の割り切り）

今回は検証用なので、Honeycomb キーと Cognito のクライアントシークレットを **SSM Parameter Store（SecureString）に Terraform から値ごと入れて**いる（`ssm.tf`）。本来は **Secrets Manager に値を手で入れ**、Terraform 側は `lifecycle { ignore_changes = [value] }` で値を管理させず参照だけにするのが正しい。SSM の value を Terraform が持つと、state・plan に秘密が載るため。
