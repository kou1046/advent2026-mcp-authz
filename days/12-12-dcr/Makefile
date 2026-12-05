COMPOSE := docker compose -f deploy/local/compose.yaml

# cloudflared のログから、quick tunnel の URL が出るまで待って取り出す。
tunnel_url = until url=$$($(COMPOSE) logs $(1) 2>&1 | grep -o 'https://[a-z0-9-]*\.trycloudflare\.com' | tail -1); [ -n "$$url" ]; do sleep 1; done; echo $$url

.PHONY: up tunnel kc register loot seed block clients smoke logs down

# MCP サーバー・Keycloak・nginx を立ち上げて、realm を作り、DCR の窓口を匿名で開ける。
up:
	AUTH_SERVER=$(AUTH_SERVER) $(COMPOSE) up -d --build mcp keycloak nginx
	sh deploy/local/keycloak-setup.sh

# トンネルを2本立てて、認可サーバーと MCP サーバーを外に出す。
# （本物の claude.ai を繋ぐ「おまけ」用。攻撃の本編は手元の 127.0.0.1 だけで完結する）
tunnel: up
	$(COMPOSE) --profile tunnel up -d --no-deps --force-recreate cloudflared-as cloudflared-mcp
	@as=$$($(call tunnel_url,cloudflared-as)); \
		mcp=$$($(call tunnel_url,cloudflared-mcp)); \
		AUTH_SERVER=$$as $(COMPOSE) up -d --no-deps mcp keycloak && \
		MCP_URL=$$mcp/mcp sh deploy/local/keycloak-setup.sh && \
		$(COMPOSE) restart nginx && \
		echo "認可サーバー: $$as/realms/mcp" && \
		echo "claude.ai に登録する URL: $$mcp/mcp"

# 認可サーバーの設定だけ流し直す（realm や DCR の窓口を作り直す）。
kc:
	sh deploy/local/keycloak-setup.sh

# 攻撃者になって /register を叩き、罠の認可 URL を出す。
#   AS=... 認可サーバー（既定 http://127.0.0.1:8180/realms/mcp）
#   CB=... 戻り先（既定 https://attacker.example/callback）
register:
	go run ./cmd/attacker register

# 奪った認可コードをトークンに換えて、alice として MCP を叩く：make loot CODE=xxxx
loot:
	go run ./cmd/attacker loot "$(CODE)"

# alice に秘密のメモを仕込む（戦利品の中身）。
seed:
	sh deploy/local/seed.sh

# Day 4 の登録ポリシー（Trusted Hosts）を戻して、DCR の窓口を塞ぐ。
block:
	sh deploy/local/block.sh

# realm のクライアント一覧を出す（/register のたびに増えるのを見る）。
clients:
	sh deploy/local/clients.sh

smoke:
	sh deploy/local/smoke.sh

logs:
	$(COMPOSE) logs -f mcp keycloak nginx

# トンネルも含めて全部止める。試し終わったら必ず（ログに残る code / token を消すため）。
down:
	$(COMPOSE) --profile tunnel down
	rm -f .attacker.json
