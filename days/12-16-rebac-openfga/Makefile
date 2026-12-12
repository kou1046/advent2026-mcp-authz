COMPOSE := docker compose -f deploy/local/compose.yaml

.PHONY: up exp logs down

# OpenFGA・Postgres・Keycloak・自作 PDP・MCP を立ち上げ、realm（ユーザー alice/bob/carol）を入れる。
# store "notes" と authorization model は MCP が起動時に OpenFGA へ用意する。
up:
	$(COMPOSE) up -d --build openfga db keycloak pdp mcp
	sh deploy/local/keycloak-setup.sh

# alice がメモを作り、bob に共有する。関係（owner/viewer/editor）で許可／拒否が決まるのを見る。
# 一覧は Search（OpenFGA の ListObjects）、点チェックは Evaluation（OpenFGA の Check）。
exp:
	go run ./cmd/exp

# ログ。MCP が PDP に何を聞き、PDP が OpenFGA に何を流したかをここで見る。
logs:
	$(COMPOSE) logs -f mcp pdp openfga keycloak

# 全部止める。memory datastore なので、関係タプルもここで消える。
down:
	$(COMPOSE) down
	rm -f .passwords
