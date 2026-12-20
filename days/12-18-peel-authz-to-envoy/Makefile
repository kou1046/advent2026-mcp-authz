COMPOSE := docker compose -f deploy/local/compose.yaml

.PHONY: up exp token logs down

# issuer・OpenFGA・Postgres・自作 PDP・MCP・Envoy を立ち上げる。
# store "notes" と authorization model は MCP が起動時に OpenFGA へ用意する。
# 認可の検証(jwt_authn)と PEP(ext_authz)は Envoy の中。アプリにはもう無い。
up:
	$(COMPOSE) up -d --build issuer openfga db pdp mcp envoy

# 実験。issuer からトークンをもらい、Envoy(:10000) 越しに MCP を叩く。
# 200=通過 / 401=Envoy jwt_authn で拒否 / 403=Envoy ext_authz→PDP で拒否、が並ぶ。
exp:
	go run ./cmd/exp

# 手でトークンが欲しいとき：make token SUB=alice
SUB ?= alice
token:
	@curl -s "http://127.0.0.1:9000/token?sub=$(SUB)" | sed 's/.*"access_token":"\([^"]*\)".*/\1/'

# ログ。Envoy が jwt_authn / ext_authz でどう捌いたか、PDP が何を判定したかを見る。
logs:
	$(COMPOSE) logs -f envoy mcp pdp openfga issuer

# 全部止める。memory datastore なので関係タプルもここで消える。
down:
	$(COMPOSE) down
