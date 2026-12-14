COMPOSE := docker compose -f deploy/local/compose.yaml

.PHONY: up share exp logs down

# OpenFGA・Postgres・Keycloak・自作 PDP・MCP を立ち上げ、realm（ユーザー alice/bob/carol）を入れる。
# store "notes" と authorization model は MCP が起動時に OpenFGA へ用意する。
up:
	$(COMPOSE) up -d --build openfga db keycloak pdp mcp
	sh deploy/local/keycloak-setup.sh

# alice が carol に「2秒だけ」viewer 共有する（期限つき＝ABAC）。貸した直後は carol が読める。
# 同じメモを使い回すので、期限切れ後にもう一度叩くと「残った古いタプルと二重書き込みにならないか」も見られる。
share:
	go run ./cmd/exp share

# carol が自分の見れるメモを読む（read-only）。時間をおいて叩き直すと、同じコマンドなのに結果が変わる。
# 期限内＝読める／期限切れ＝点チェックも一覧も落ちる（判定のたびに PDP が current_time を渡す）。
exp:
	go run ./cmd/exp read

# ログ。MCP が PDP に何を聞き、PDP が OpenFGA に何を流したかをここで見る。
logs:
	$(COMPOSE) logs -f mcp pdp openfga keycloak

# 全部止める。memory datastore なので、関係タプルもここで消える。
down:
	$(COMPOSE) down
	rm -f .passwords .shared-note
