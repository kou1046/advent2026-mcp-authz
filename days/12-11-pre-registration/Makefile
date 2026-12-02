COMPOSE := docker compose -f deploy/local/compose.yaml

# cloudflared のログから、quick tunnel の URL が出るまで待って取り出す。
tunnel_url = until url=$$($(COMPOSE) logs $(1) 2>&1 | grep -o 'https://[a-z0-9-]*\.trycloudflare\.com' | tail -1); [ -n "$$url" ]; do sleep 1; done; echo $$url

.PHONY: up tunnel kc probe clients smoke logs down

# MCP サーバー・Keycloak・nginx を立ち上げて、Keycloak に realm と claude.ai 用のクライアント（静的登録）を作る。
up:
	AUTH_SERVER=$(AUTH_SERVER) $(COMPOSE) up -d --build mcp keycloak nginx
	WILDCARD=$(WILDCARD) sh deploy/local/keycloak-setup.sh

# トンネルを2本立てて、claude.ai に登録する URL を出す。
# どちらの URL もトンネルを立てるまでわからないので、先に2本とも立ててから、
# 認可サーバーの URL を Keycloak（外から見える URL）と MCP サーバー（メタデータに書く issuer）に渡して作り直し、
# MCP サーバーの URL を Keycloak の aud（Audience マッパー）に入れる。
# Keycloak は作り直すと中身が消えるので、realm とクライアントもここで作り直す（パスワードもここで表示される）。
# cloudflared は作り直す（使い回すと、ログに残った前回の URL を拾ってしまう）。
# --no-deps は、依存先の mcp や keycloak を、AUTH_SERVER のない既定の設定で作り直させないため。
tunnel: up
	$(COMPOSE) --profile tunnel up -d --no-deps --force-recreate cloudflared-as cloudflared-mcp
	@as=$$($(call tunnel_url,cloudflared-as)); \
		mcp=$$($(call tunnel_url,cloudflared-mcp)); \
		AUTH_SERVER=$$as $(COMPOSE) up -d --no-deps mcp keycloak && \
		WILDCARD=$(WILDCARD) MCP_URL=$$mcp/mcp sh deploy/local/keycloak-setup.sh && \
		$(COMPOSE) restart nginx && \
		echo "認可サーバー: $$as/realms/mcp" && \
		echo "claude.ai に登録する URL: $$mcp/mcp（「独自の OAuth クライアント」で client_id に claude-ai）"

# トンネルはそのままで、クライアントの redirect_uri だけ入れ替える。
# 例：WILDCARD=1 make kc（https://* にサボる）／ make kc（完全一致に戻す）
kc:
	@mcp=$$($(COMPOSE) logs cloudflared-mcp 2>/dev/null | grep -o 'https://[a-z0-9-]*\.trycloudflare\.com' | tail -1); \
		[ -n "$$mcp" ] || mcp=http://127.0.0.1:8080; \
		WILDCARD=$(WILDCARD) MCP_URL=$$mcp/mcp sh deploy/local/keycloak-setup.sh

# 認可の入口を、claude-ai の client_id で、戻り先だけ変えて叩く（claude.ai の戻り先／よその戻り先）。
probe:
	sh deploy/local/probe.sh

# realm のクライアント一覧を数える。繋ぎ直しても増えないことを見る（12/6 の DCR と比べる）。
clients:
	sh deploy/local/clients.sh

smoke:
	sh deploy/local/smoke.sh

logs:
	$(COMPOSE) logs -f mcp keycloak nginx

# トンネルも含めて全部止める。試し終わったら必ず。
down:
	$(COMPOSE) --profile tunnel down
