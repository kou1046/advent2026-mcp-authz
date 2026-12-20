COMPOSE := docker compose -f deploy/local/compose.yaml

.PHONY: up kc exp outage recover no-aud no-cache logs down

# Keycloak・MCP・gateway（Envoy）・交換アダプタ・下流 A/B/C を立ち上げ、realm（token exchange 有効）を入れる。
# token exchange は gateway の中。MCP にはもう無い（交換のコードも、secret も）。
up:
	$(COMPOSE) up -d --build
	sh deploy/local/keycloak-setup.sh

# 認可サーバーの設定だけ流し直す。
kc:
	sh deploy/local/keycloak-setup.sh

# 実験。alice として MCP の read_remote で下流 A・B・C を読む。
# MCP は aud=mcp-server のトークンを付けたまま出すだけ。下流に届くころには aud=downstream-x になっている。
exp:
	go run ./cmd/exp

# 交換アダプタを止める。gateway は付け替えられないので、下流に出さずに断る（fail-closed）。make exp で見る。
outage:
	$(COMPOSE) stop exchanger
	@echo "→ 交換アダプタを止めた。make exp で『下流に出ない』を見る。戻すのは make recover。"

recover:
	$(COMPOSE) start exchanger

# alice のトークンの aud から gateway を外す。Keycloak が交換を断る様子を make exp で見る。戻すのは make kc。
no-aud:
	GATEWAY_IN_AUD=false sh deploy/local/keycloak-setup.sh
	@echo "→ aud から gateway を外した。make exp で『Client is not within the token audience』を見る。戻すのは make kc。"

# 交換アダプタのキャッシュを切る。毎回、認可サーバーまで頼みに行くのを make exp の④で見る。戻すのは make up。
no-cache:
	NO_CACHE=true $(COMPOSE) up -d --no-deps --force-recreate exchanger

# ログ。交換アダプタが何を何に付け替えたか、下流に届いたトークンの aud は何かを見る。
logs:
	$(COMPOSE) logs -f exchanger gateway mcp downstream-a downstream-b downstream-c

# 全部止める。試し終わったら必ず（realm とパスワードは作り直しなので消す）。
down:
	$(COMPOSE) down
	rm -f .passwords
