# Day 23 — MCP gateway を AWS（ECS）に出す。
#
# ローカルでのビルド・コード生成と、ECR へのイメージ push をまとめる。apply は Terraform（deploy/aws）側で。
#
# 使い方の例：
#   make build                 # go build ./...
#   make gen                   # OpenAPI から adapter のコードを生成
#   make tidy                  # go mod tidy
#   make push AWS_ACCOUNT=123456789012 AWS_REGION=ap-northeast-1 TAG=v1
#     → adapter / aggregator / mcp / envoy / collector の5イメージを ECR に push

AWS_ACCOUNT ?= 000000000000
AWS_REGION  ?= ap-northeast-1
TAG         ?= latest
# ECR のリポジトリ名の接頭辞。Terraform（deploy/aws）の local.name に合わせる。
# 例：advent-mcp-gw/adapter。環境に合わせて REPO_NS を上書きする。
REPO_NS     ?= advent-mcp-gw
REGISTRY    := $(AWS_ACCOUNT).dkr.ecr.$(AWS_REGION).amazonaws.com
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
