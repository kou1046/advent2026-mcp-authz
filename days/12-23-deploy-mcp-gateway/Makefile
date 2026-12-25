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
#   make plan / make apply     # Terraform（terraform/）の plan / apply
#   make deploy                # apply してから push（ECR を作ってイメージを入れる）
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
PLATFORM    ?= linux/amd64

# Go 製（1つの go.Dockerfile を build-arg CMD で使い回す）。
GO_CMDS  := adapter aggregator mcp
# 設定注入系（それぞれ専用の Dockerfile）。
AUX      := envoy collector

.PHONY: build gen tidy vet login push push-go push-aux $(addprefix push-,$(GO_CMDS)) $(addprefix push-,$(AUX))

# --- ローカル ---

build:
	go build ./...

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
$(addprefix push-,$(GO_CMDS)): push-%:
	docker buildx build --platform $(PLATFORM) \
	 -f go.Dockerfile --build-arg CMD=$* \
	 -t $(REGISTRY)/$(REPO_NS)/$*:$(TAG) --push .

# 設定注入系：deploy/<名前>/Dockerfile を建て、同名リポジトリに push。
$(addprefix push-,$(AUX)): push-%:
	docker buildx build --platform $(PLATFORM) \
	 -t $(REGISTRY)/$(REPO_NS)/$*:$(TAG) --push deploy/$*

# --- Terraform（terraform/）---

TF := terraform -chdir=terraform

.PHONY: init plan apply output destroy deploy

# .terraform が無いときだけ init（初回は自動、2回目以降は走らない＝重くない）。
terraform/.terraform:
	$(TF) init

# provider 更新などで明示的に init し直したいとき。
init:
	$(TF) init

plan: terraform/.terraform
	$(TF) plan

apply: terraform/.terraform
	$(TF) apply

destroy: terraform/.terraform
	$(TF) destroy

output:
	$(TF) output

# apply で ECR まで作ってから、イメージを push（ECS タスクが起動する）。
deploy: apply push
