COMPOSE := docker compose -f deploy/local/compose.yaml

# Keycloak 側のトグルは環境変数で渡す（keycloak-setup.sh が読む）。
#   WILDCARD=1       redirect_uri をワイルドカードでも登録する（①）
#   PKCE_REQUIRED=1  Keycloak で PKCE を必須にする（③の足掻きを止める）
KCENV := WILDCARD=$(WILDCARD) PKCE_REQUIRED=$(PKCE_REQUIRED) REDIRECT_WILDCARD=$(REDIRECT_WILDCARD)

# クライアント側のトグルも環境変数で渡す（compose が client の command に展開する）。既定は守りあり。
#   PKCE=off|plain       クライアントが出す PKCE（既定 s256）（③）
#   NO_STATE=1           戻ってきた state を照合しない（②）
#   ATTACK=steal|csrf|pkce|off  メモ帳下部の攻撃者ゾーンに出す罠（既定 steal＝①）
CLIENTENV := CLIENT_PKCE=$(PKCE) CHECK_STATE=$(if $(NO_STATE),false,true) CLIENT_ATTACK=$(ATTACK)

.PHONY: up kc down logs

# 立ち上げて、realm とクライアントを作る。
#   段1（①）： WILDCARD=1 make up                      ゾーン＝redirect_uri 差し替え
#   段2（②）： ATTACK=csrf NO_STATE=1 PKCE=off make up  ゾーン＝ログイン CSRF
#   段3（②+PKCE）： ATTACK=csrf NO_STATE=1 make up       state なしでも PKCE で止まる
#   段4（③ PKCE なし）： ATTACK=pkce PKCE=off make up    漏れた未使用コードが /token を通る
#   段5（③ PKCE あり）： ATTACK=pkce make up             verifier を持たず弾かれる
#   段5の足掻き（plain）： ATTACK=pkce PKCE=plain make up → 止めるのは PKCE_REQUIRED=1 make kc
up:
	$(CLIENTENV) $(COMPOSE) up -d --build
	$(KCENV) sh deploy/local/keycloak-setup.sh

# realm を作り直さずに、トグルだけ入れ替える（クライアントの redirect_uri と PKCE を上書き）。
#   例）WILDCARD=1 make kc
kc:
	$(KCENV) sh deploy/local/keycloak-setup.sh

logs:
	$(COMPOSE) logs -f mcp client attacker keycloak

# 全部止める。Keycloak と Postgres は中身を持たないので、作り直すと realm もメモも消える。
down:
	$(COMPOSE) down
