COMPOSE := docker compose -f deploy/local/compose.yaml
DS := mcp downstream-a downstream-b downstream-c

.PHONY: up kc half fixed attack seed logs down

# Keycloak・MCP・下流 A/B/C を立ち上げ、realm（token exchange 有効）を入れる。
# 既定は「丸腰」：MCP=passthrough ／ 下流は aud 無検証。実験1はこのまま make attack。
up:
	$(COMPOSE) up -d --build keycloak $(DS)
	sh deploy/local/keycloak-setup.sh

# 認可サーバーの設定だけ流し直す。
kc:
	sh deploy/local/keycloak-setup.sh

# 追加の手：下流だけ aud 検証（MCP は passthrough のまま）。横流しが機能しなくなるのを見る。
half:
	MCP_MODE=passthrough CHECK_AUD=true $(COMPOSE) up -d --no-deps --force-recreate $(DS)
	@echo "→ 下流だけ aud 検証（MCP は passthrough）。make attack で『横流しが動かない』を見る。"

# 実験2：直す。MCP は aud=downstream-x に取り替えて渡す／下流は aud を検証する。
fixed:
	MCP_MODE=exchange CHECK_AUD=true $(COMPOSE) up -d --no-deps --force-recreate $(DS)
	@echo "→ 直すモード（exchange＋下流 aud 検証）。make attack で封じ込めを見る。"

# 攻撃者になって、乗っ取った A からトークンを1枚盗み、A/B/C に使い回す。
attack:
	go run ./cmd/attacker

# （おまけ）alice に秘密のメモを仕込む。read_note / write_note を試すとき用。
seed:
	sh deploy/local/seed.sh

# ログ。下流に届いたトークンの aud と、通った/弾かれたをここで見る。
logs:
	$(COMPOSE) logs -f $(DS) keycloak

# 全部止める。試し終わったら必ず（realm とパスワードは作り直しなので消す）。
down:
	$(COMPOSE) down
	rm -f .passwords
