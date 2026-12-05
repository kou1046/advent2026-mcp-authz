COMPOSE := docker compose -f deploy/local/compose.yaml

.PHONY: up kc seed cimd loot ssrf defend logs smoke down

# MCP サーバー・Keycloak（CIMD 有効）・nginx・攻撃者サーバー・内部サービスを立ち上げ、realm と CIMD ポリシーを入れる。
up:
	$(COMPOSE) up -d --build mcp keycloak nginx attacker internal
	sh deploy/local/keycloak-setup.sh

# 認可サーバーの設定だけ流し直す（realm や CIMD ポリシーを作り直す）。
kc:
	sh deploy/local/keycloak-setup.sh

# alice に秘密のメモを仕込む（なりすましの戦利品）。
seed:
	sh deploy/local/seed.sh

# 攻撃者になって、CIMD 文書の URL を client_id にした罠の認可 URL を出す（client_name: Claude）。
cimd:
	go run ./cmd/attacker cimd

# 奪った認可コードをトークンに換えて、alice として MCP を叩く：make loot CODE=xxxx
loot:
	go run ./cmd/attacker loot "$(CODE)"

# client_id に内部サービスの URL を入れて /authorize を叩く。認可サーバーが取りに行くか見る。
ssrf:
	go run ./cmd/attacker ssrf

# 守りをかける（CIMD の許可ドメインを claude.ai だけに締める）。そのあと cimd / ssrf を叩き直すと弾かれる。
defend:
	sh deploy/local/defend.sh

# ログ。内部サービスに「認可サーバーからの GET」が届くか（＝SSRF 成立）を、ここで見る。
logs:
	$(COMPOSE) logs -f internal attacker keycloak mcp

smoke:
	sh deploy/local/smoke.sh

# 全部止める。試し終わったら必ず（ログに残る code / token と .attacker.json を消す）。
down:
	$(COMPOSE) down
	rm -f .attacker.json
