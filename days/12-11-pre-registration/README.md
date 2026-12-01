# 12/11 claude.ai の OAuth クライアントを、静的登録で手で作る

記事：https://qiita.com/kou1046/items/10a8d9c818b1e66f02c4

12/6 の構成（MCP サーバーがトークンを確かめる、realm は1つ）を土台に、claude.ai の登録のしかただけを、DCR から静的登録に変えます。Keycloak に claude.ai 用のクライアント（`claude-ai`）を手で1つ作り、DCR の窓口は閉じます。そのクライアントの `redirect_uri` を、完全一致とワイルドカード（`https://*`）で切り替えて、よその戻り先が通るかを見ます。

## 動かす

Docker、make、jq、openssl が要ります。

```sh
make tunnel             # 立ち上げて、claude.ai に登録する URL を出す（alice のパスワードもここで表示される）
make probe              # 認可の入口を、claude.ai の戻り先／よその戻り先で叩き、通れば alice でログインして、認可コードの返し先を見る
make clients            # realm のクライアントを数える（繋ぎ直しても claude-ai の1つのまま）
WILDCARD=1 make kc      # redirect_uri を https://* にする（サボった状態）
make kc                 # redirect_uri を完全一致に戻す
make logs               # 届いたリクエストのログを見る
make down               # 試し終わったら、トンネルごと止める
```

claude.ai のカスタムコネクターには、`make tunnel` が表示する URL を登録し、「OAuth クライアント」で「独自の OAuth クライアントを使用する」を選んで、クライアント ID に `claude-ai` を入れます（シークレットは空）。

トンネルを使わずに手元だけで試すなら、`make up` → `make smoke`。

## Keycloak の設定（keycloak-setup.sh）

| 項目 | 値 |
|---|---|
| realm | `mcp`（ユーザーは alice。パスワードは起動のたびにランダムに作り、`.passwords` に書く） |
| クライアント | `claude-ai`。public client（シークレットなし）、PKCE は S256 必須 |
| redirect_uri | 既定は `https://claude.ai/api/mcp/auth_callback` だけ（完全一致）。`WILDCARD=1` で `https://*` |
| DCR | 閉じている（Trusted Hosts のポリシーで、信じるホストを空にする） |
| aud | Audience マッパーで MCP サーバーの URL を入れる（12/6 と同じ） |

## 構成

12/6 と同じです（claude.ai → Cloudflare → cloudflared → nginx → MCP サーバー／Keycloak）。

| パス | 中身 |
|---|---|
| `cmd/mcp/` | MCP サーバー本体（12/6 のまま。トークンの署名・iss・aud・exp を確かめる） |
| `internal/notes/` | メモの保存（メモリ） |
| `deploy/local/` | Docker Compose、nginx、Keycloak の設定、`probe.sh`（戻り先を変えて叩き、認可コードの返し先の URL をそのまま出す）、`clients.sh`（クライアントを数える）、smoke テスト |
