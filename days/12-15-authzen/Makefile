COMPOSE := docker compose -f deploy/local/compose.yaml

.PHONY: up exp grow logs down

# Keycloak・自作 PDP・MCP を立ち上げ、realm（ロール reader/writer/admin とユーザー）を入れる。
# PDP の既定ポリシーは policy.base.yaml（delete の rule はまだ無い）。
up:
	$(COMPOSE) up -d --build db keycloak pdp mcp
	sh deploy/local/keycloak-setup.sh

# 3人がそれぞれ read / write / delete を試す。PDP が許可／拒否のどちらを返すかを見る。
# grow の前に叩くと：reader は書けない、delete は誰もできない。
# grow の後に叩くと：admin だけ delete が通る（コードは1行も触っていない）。
exp:
	go run ./cmd/exp

# ルールを育てる：PDP のポリシーを grown（policy.yaml）に差し替えて PDP だけ作り直す。
# can_delete←admin が足される。MCP（PEP）は無改修。
grow:
	POLICY_FILE=policy.yaml $(COMPOSE) up -d --no-deps --force-recreate pdp
	@echo "→ PDP のポリシーを grown に差し替えました。MCP は無改修。もう一度 make exp で変化を見る。"

# ログ。MCP が PDP に何を聞いて、PDP が何を返したかをここで見る。
logs:
	$(COMPOSE) logs -f mcp pdp keycloak

# 全部止める。試し終わったら必ず（realm とパスワードは作り直しなので消す）。
down:
	$(COMPOSE) down
	rm -f .passwords
