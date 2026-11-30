COMPOSE := docker compose --env-file .env -f deploy/local/compose.yaml
TF := terraform -chdir=deploy/cloudflare
GATE ?= none

.PHONY: up tunnel smoke gate check logs down destroy

# MCP サーバーだけを手元に立ち上げる。
up: .env
	$(COMPOSE) up -d --build mcp

# Cloudflare 側（トンネル・DNS・守り）を立てて、トンネルのトークンを .env に書く。
# 守りは GATE=none（素）・header（試す①）・access（試す②）で選ぶ。
gate:
	$(TF) init -input=false >/dev/null
	$(TF) apply -input=false -var gate=$(GATE)
	@echo "TUNNEL_TOKEN=$$($(TF) output -raw tunnel_token)" > .env
	@echo "claude.ai に登録する URL: $$($(TF) output -raw mcp_url)"

# 名前付きトンネルで自分のドメインに出す。先に make gate。
tunnel: up
	@grep -q '^TUNNEL_TOKEN=.' .env || { echo "先に make gate で Cloudflare 側を立ててください"; exit 1; }
	$(COMPOSE) --profile tunnel up -d cloudflared

smoke:
	sh deploy/local/smoke.sh

# 外から、合言葉なし・ありで叩いて、Cloudflare で止まるかを見る。
check:
	MCP_URL=$$($(TF) output -raw mcp_url) \
	API_KEY=$$($(TF) output -raw api_key) \
	ACCESS_AUTHORIZATION=$$($(TF) output -raw access_authorization) \
	sh deploy/local/check.sh

logs:
	$(COMPOSE) logs -f mcp

# トンネルも含めて全部止める。試し終わったら必ず。
down:
	$(COMPOSE) --profile tunnel down

# Cloudflare 側も片付ける（トンネル・DNS・WAF のルール・Access）。
destroy: down
	$(TF) destroy -input=false
	@rm -f .env

.env:
	@touch .env
