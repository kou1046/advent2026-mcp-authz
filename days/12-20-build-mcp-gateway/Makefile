COMPOSE := docker compose -f deploy/local/compose.yaml

.PHONY: up exp logs down

# issuer・Envoy・pdp・集約サーバー・mcp-a・mcp-b を立ち上げる。
up:
	$(COMPOSE) up -d --build

# 実験。alice と bob で Envoy(:10000) 経由で gateway を叩き、①〜⑧を出力する。
exp:
	go run ./cmd/exp

# ログ。集約サーバーの tools/list マージ・tools/call の from_aud→to_aud・cached、Envoy・PDP・MCP を見る。
logs:
	$(COMPOSE) logs -f aggregator envoy pdp mcp-a mcp-b

# 全部止める。
down:
	$(COMPOSE) down
