# 12/9 PKCE しか勝たん。OAuth の守りを一つずつぶっ壊して確かめる

記事：https://qiita.com/kou1046/items/365edd73a3adb813338e

claude.ai の代わりに、自作の擬似クライアント（public client）でログインの流れを壊して試します。`redirect_uri`・`state`・PKCE の守りを1つずつ外し、攻撃がどこで止まり、どこで通ってしまうのかを見ます。

claude.ai は出てこないので、トンネルも nginx の IP 絞りも使わず、全部ローカル（127.0.0.1）で動かします。

## 動かす

Docker、make、jq が要ります。

```sh
make up        # mcp・db・keycloak・client・attacker を立ち上げ、realm とクライアントを作る
make logs      # 届いたリクエストのログを見る
make down      # 試し終わったら止める（realm もメモも消える）
```

ブラウザで開くところ（どれもループバックに解決されるので hosts いじりは不要）。

| URL | 役 |
|---|---|
| http://app.localhost:3000 | 擬似クライアント（claude.ai 役のメモ帳）。⚙設定で、いま効いている守りを確認できる。ページ下部に、その段の罠を出す「攻撃者ゾーン」 |
| http://attacker.localhost:4000 | 攻撃者ページ（別ホスト＝別オリジン）。攻撃者が拾った認可コードの収集ログ（各行から `/token` で戦利品まで） |
| http://127.0.0.1:8180/admin/ | Keycloak 管理画面（`admin` / `admin`） |

攻めの道具は、被害者のメモ帳ページ下部の「**攻撃者ゾーン**」に仕込んであります（`ATTACK` で段ごとに切り替わる）。攻撃者ページ（別ホスト）は、そこで拾えたコードが流れてくる**収集ログ**に絞ってあります。

ユーザーは `alice`（被害者）と `mallory`（攻撃者）。パスワードは起動のたびにランダムに作り、表示したうえで `.passwords` にも書き出します（リポジトリには入れません）。

## 守りのトグルと、段ごとの起動

守りと「攻撃者ゾーンに出す罠」は、起動コマンドの環境変数で切り替えます（記事の「このコマンドで起動すると前提が整う」に合わせています）。

| 環境変数 | 既定 | 効果 | 渡し先 |
|---|---|---|---|
| `ATTACK` | `steal` | 攻撃者ゾーンに出す罠：`steal`(①)／`csrf`(②)／`pkce`(③)／`off` | `make up` |
| `NO_STATE` | （なし） | 戻ってきた `state` を照合しない（②） | `make up` |
| `PKCE` | `s256` | クライアントが出す PKCE：`off`／`plain`／`s256`（③） | `make up` |
| `WILDCARD` | （なし） | `redirect_uri` をワイルドカードでも登録（①） | `make up`／`make kc` |
| `PKCE_REQUIRED` | （なし） | Keycloak で PKCE を必須（S256 のみ）にする（③の足掻きを止める） | `make up`／`make kc` |

記事の段に対応する起動：

```sh
WILDCARD=1 make up                      # 段1 ①：redirect_uri を差し替えて認可コードを盗む
ATTACK=csrf NO_STATE=1 PKCE=off make up # 段2 ②：ログイン CSRF（通る）
ATTACK=csrf NO_STATE=1 make up          # 段3 ②+PKCE：同じ操作でも /token で止まる
ATTACK=pkce PKCE=off make up            # 段4 ③：漏れた未使用コードが /token を通る
ATTACK=pkce make up                     # 段5 ③：verifier を持たず弾かれる
ATTACK=pkce PKCE=plain make up          # 段6 ③：plain で設定されていると通ってしまう
PKCE_REQUIRED=1 make kc                 #   → Keycloak を S256 必須にして plain を封じる
```

`make kc` は realm を作り直さずに、Keycloak 側のトグル（`WILDCARD`・`PKCE_REQUIRED`）だけ入れ替えます。クライアント側（`ATTACK`・`NO_STATE`・`PKCE`）は起動時に決まるので、変えるには `make up` し直します。`http://app.localhost:3000/settings` は、いま効いている守りの表示専用ページです。

> メモ：認可コードは **1 回限りの消費（single-use）** で寿命も短い（~1 分）。段2〜6 で「漏れたコード」を使うときは、取り立てを素早く・1 回だけ。`/token で止まりました` の多くは、使用済み／期限切れのコードです。

## 構成

- client（擬似クライアント）：Go 1バイナリ、サーバーサイドレンダリング。public client（`client_secret` なし）。`state` と `code_verifier` はサーバー側 session に隠し、`/callback` は pending session がなければ門前払い。MCP サーバーとは MCP プロトコル（`tools/call`：`read_note` / `write_note`）で話す。ページ下部の「攻撃者ゾーン」（`-attack`）が段ごとの罠を出す。門前払い画面は、`Referrer-Policy: unsafe-url` ＋ 攻撃者ホストの 1×1 画像で、URL に乗った code を Referer 経由で漏らす実演も兼ねる
- attacker（攻撃者ページ）：別ホスト。`/` は拾った認可コードの**収集ログ**（コピー／`/token` へ）。攻めのエンドポイントは ① `/steal`（redirect_uri 差し替えの着地点）、② `/trap`（ログイン CSRF の罠リンク生成）、③ `/redeem`（漏れたコードを `/token` へ。`plain` の足掻き用に `code_verifier` も受ける）、`/pixel`（Referer 漏れの受け皿。拾った code をログに出す）
- mcp：Day 7 相当。realm は1つ、トークンを確かめてメモを持ち主（`iss` と `sub`）で絞る。メモは Postgres
- keycloak：realm は `memo` 1つ。擬似クライアントは DCR ではなく最初から登録。`redirect_uri` の完全一致/ワイルドカードと、PKCE 必須/任意を切り替えられる
- db：Postgres。起動時に `db/schema.sql` を流す。ボリュームは持たないので、作り直すと中身は消える

SQL は `db/query.sql` に書き、[sqlc](https://sqlc.dev/) で `internal/notes/db` に Go のコードを作っています。

```sh
docker run --rm -v "$PWD":/src -w /src sqlc/sqlc:1.31.1 generate
```

| パス | 中身 |
|---|---|
| `cmd/mcp/` | MCP サーバー本体（Day 7 相当） |
| `cmd/client/` | 擬似クライアント（web） |
| `cmd/attacker/` | 攻撃者ページ（web） |
| `internal/mcpclient/` | MCP サーバーをツール単位で叩く小さなクライアント（client と attacker が使う） |
| `internal/notes/` | メモの保存（Postgres。`db/` は sqlc が作ったコード） |
| `deploy/local/` | Docker Compose、Keycloak の設定スクリプト |
