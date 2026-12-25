# Day 23 — MCP gateway を AWS（ECS）に出す。
#
# ローカルのビルド・コード生成、ECR への push、Terraform（terraform/）の操作をまとめる。
#
# 使い方の例：
#   make build                 # go build ./...
#   make gen                   # OpenAPI から adapter のコードを生成
#   make tidy                  # go mod tidy
#   make push                  # 5イメージを ECR に push（account/region は SSO セッションから自動）
#     → adapter / aggregator / mcp / envoy / collector
#   必要なら上書き： make push AWS_REGION=... TAG=v1
#   make plan / make apply     # infra のライフサイクル：Terraform（terraform/）の plan / apply
#   make deploy                # app のライフサイクル：build/push して ECS を引き直す（apply は呼ばない）
#   make output                # 出力（claude の client id/secret、mcp_url など）

# account と region は aws sso login 中のセッションから取る（渡さなくてよい）。
# ?= と = の遅延評価なので、build/gen 等 AWS 不要のターゲットでは実行されない。
AWS_ACCOUNT ?= $(shell aws sts get-caller-identity --query Account --output text)
AWS_REGION  ?= $(shell aws configure get region)
TAG         ?= latest
# ECR のリポジトリ名の接頭辞。Terraform（terraform/）の local.name に合わせる。
# 例：advent-mcp-gw/adapter。環境に合わせて REPO_NS を上書きする。
REPO_NS     ?= advent-mcp-gw
REGISTRY     = $(AWS_ACCOUNT).dkr.ecr.$(AWS_REGION).amazonaws.com
# ECS（app のライフサイクル用）。クラスタ名は Terraform の local.name と同じ。
CLUSTER     ?= advent-mcp-gw
SERVICES    := envoy adapter aggregator mcp-a mcp-b collector

# Go 製（1つの go.Dockerfile を build-arg CMD で使い回す）。
GO_CMDS  := adapter aggregator mcp
# 設定注入系（それぞれ専用の Dockerfile）。
AUX      := envoy collector

.PHONY: build lambda gen tidy vet login push push-go push-aux $(addprefix push-,$(GO_CMDS)) $(addprefix push-,$(AUX))

# --- ローカル ---

build:
	go build ./...

# Pre-Token-Generation Lambda（cmd/pretoken）を arm64 の bootstrap にして zip にする。
# Terraform（terraform/lambda.tf）がこの zip を参照してデプロイする。make apply の前に回す。
lambda:
	mkdir -p build
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -tags lambda.norpc -o build/bootstrap ./cmd/pretoken
	cd build && zip -q -FS pretoken.zip bootstrap
	@echo "built build/pretoken.zip"

vet:
	go vet ./...

tidy:
	go mod tidy

# OpenAPI（api/adapter.yaml）から adapter の型・サーバー stub を再生成する。
gen:
	oapi-codegen -config api/oapi-codegen.yaml api/adapter.yaml

# --- ECR ---

# ECR にログインする（docker login）。
login:
	aws ecr get-login-password --region $(AWS_REGION) \
	 | docker login --username AWS --password-stdin $(REGISTRY)

# 全イメージを push。
push: login push-go push-aux

push-go: $(addprefix push-,$(GO_CMDS))

push-aux: $(addprefix push-,$(AUX))

# Go 製：go.Dockerfile を CMD 違いで建て、ECR のリポジトリ名＝CMD 名に push。
# ホスト(Apple Silicon)でネイティブに arm64 を建てる。Fargate も ARM64 なので buildx/QEMU 不要。
$(addprefix push-,$(GO_CMDS)): push-%:
	docker build -f go.Dockerfile --build-arg CMD=$* \
	 -t $(REGISTRY)/$(REPO_NS)/$*:$(TAG) .
	docker push $(REGISTRY)/$(REPO_NS)/$*:$(TAG)

# 設定注入系：deploy/<名前>/Dockerfile を建て、同名リポジトリに push。
$(addprefix push-,$(AUX)): push-%:
	docker build -t $(REGISTRY)/$(REPO_NS)/$*:$(TAG) deploy/$*
	docker push $(REGISTRY)/$(REPO_NS)/$*:$(TAG)

# --- Terraform（terraform/）---

# provider のグローバルキャッシュ。これが無いと .terraform/ を消すたび registry から
# 再 download（AWS provider は重い）。あれば2回目以降はキャッシュから張るだけで速い。
export TF_PLUGIN_CACHE_DIR := $(HOME)/.terraform.d/plugin-cache

TF := terraform -chdir=terraform

.PHONY: init plan apply output destroy deploy

# plan/apply/destroy の前に毎回 init する。provider/module を足したり更新したときに
# 取りこぼさないため。plugin cache のおかげで、変化が無ければ download せず速い。
init:
	@mkdir -p "$(TF_PLUGIN_CACHE_DIR)"
	$(TF) init

plan: lambda init
	$(TF) plan

apply: lambda init
	$(TF) apply

destroy: init
	$(TF) destroy

output:
	$(TF) output

# --- app のライフサイクル（infra は make apply 側）---

# イメージを build/push して、ECS に新デプロイを促す。
# 同じタグ(latest)を上書き push しても ECS は勝手に引き直さないので、force-new-deployment で引き直す。
deploy: push
	@for s in $(SERVICES); do \
	  echo "redeploy $$s"; \
	  aws ecs update-service --cluster $(CLUSTER) --service $$s \
	    --force-new-deployment --region $(AWS_REGION) >/dev/null; \
	done
