# 12/13 CIMD。登録レコードを作らない認可サーバーを、攻撃者になって突く

記事：https://qiita.com/kou1046/items/a6587410edca358b69f8

Day 12 の構成（Keycloak＋MCP サーバー＋nginx）を土台に、登録のしかたを DCR から **CIMD（Client ID Metadata Document）** に差し替えます。CIMD は登録レコードを作らず、`client_id` が URL そのもので、認可サーバーがその URL を取りに行ってメタデータ（素性）を読む方式です。

攻撃者になって、2つを確かめます。**①なりすまし**：攻撃者は自分のドメインに `client_name: Claude` の CIMD 文書を置き、alice に罠の認可 URL を踏ませて認可コードを奪う。**②SSRF**：`client_id` に内部向きの URL を仕込み、「認可サーバーが取りに行く」ことを悪用して内部サービスに到達する。最後に、許可ドメインを締めて両方を**防ぐ**。

<p align="center"><img src="../../docs/12-13-cimd/images/ssrf.drawio.svg" alt="SSRF の図。攻撃者が client_id に内部向きの URL を入れて認可サーバーに渡すと、認可サーバーが代わりにその内部を GET しに行く。外から直接は届かない内部に、認可サーバー越しに届いてしまう" width="640"></p>

## 動かす

Docker、make、jq、openssl、Go が要ります。攻撃は手元（`127.0.0.1`）だけで完結します。

```sh
make up                 # 立ち上げて、Keycloak の CIMD を有効化（alice のパスワードがここで表示される）
make seed               # alice に秘密のメモを仕込む（なりすましの戦利品）
make cimd               # 攻撃者になって CIMD 文書を配信し、罠の認可 URL を出す（client_name: Claude）
# ↑ の URL をブラウザで開き、alice でログイン・同意 → アドレスバーに ?code= が出る
make loot CODE=xxxx     # 奪ったコードをトークンに換えて、alice として MCP を叩く（なりすまし成立）
make ssrf               # client_id を内部サービスの URL にして /authorize を叩く（認可サーバーが取りに行くか見る）
make defend             # 守りをかける（許可ドメインを claude.ai のみ・https のみに締める）→ 同じ攻撃が弾かれる
make logs               # 届いたリクエストのログ（認可サーバーから内部サービスへの GET が来るか）
make down               # 試し終わったら必ず止める（ログに残る code / token と .attacker.json を消す）
```

本物の claude.ai を繋ぐ「おまけ」を試すなら、`make tunnel`（トンネルを立てて外に出す）。

### 攻撃者の道具（`cmd/attacker`）

```sh
go run ./cmd/attacker serve   # 自分のドメインに CIMD 文書（JSON）を配信し続ける（認可サーバーがここを取りに来る）
go run ./cmd/attacker cimd    # 「claude」を名乗る client_id（＝文書の URL）で、罠の認可 URL を出す
go run ./cmd/attacker loot <認可コード>   # 奪ったコードをトークンに換え、alice として MCP を叩く
go run ./cmd/attacker ssrf    # client_id を内部サービスの URL にして /authorize を叩く
```

`cimd` と `loot` の間は、`code_verifier` などを `.attacker.json` に置いて引き継ぎます。どれも curl で手でもできることを、まとめているだけです。

## Day 12（DCR）との違い

| 項目 | Day 12（DCR） | Day 13（CIMD） |
|---|---|---|
| 登録レコード | `/register` で作る（繋ぐたびに増える） | 作らない（`client_id` が URL そのもの） |
| 身元の確かめ方 | 自己申告（窓口は誰でも叩ける） | `client_id` の URL のドメインを持っている人 |
| 認可サーバーの動き | 送られた内容を登録するだけ | **その URL を自分で取りに行く**（＝SSRF の口） |
| 守り方 | Trusted Hosts で戻り先を縛る | 許可ドメイン（Trusted domains）を締める |

## 構成

<p align="center"><img src="../../docs/12-13-cimd/images/architecture.drawio.svg" alt="手元の構成図。攻撃者ゾーン（network の外）の mallory と攻撃者サーバー app.evil.example、同じ network（VPC の中）の認可サーバー（Keycloak・CIMD、許可ドメイン *.evil.example を信頼）・内部サービス secret.evil.example・MCP サーバー。認可サーバーが攻撃者サーバーと内部サービスの両方を取りに行く" width="800"></p>

Day 12 と同じ土台（Cloudflare → cloudflared → nginx → MCP サーバー／Keycloak）に、CIMD と、SSRF の的になる内部サービスを足しています。攻撃の本編は手元だけで完結し、トンネルは「おまけ」（本物の claude.ai を繋ぐ）でだけ使います。

| パス | 中身 |
|---|---|
| `cmd/mcp/` | MCP サーバー本体（Day 12 のまま。トークンの署名・iss・aud・exp を確かめる） |
| `cmd/attacker/` | 攻撃者の道具（`serve`／`cimd`／`loot`／`ssrf`） |
| `cmd/internal/` | 内部サービス（SSRF の的。本番ならクラウドメタデータ・社内 API） |
| `internal/notes/` | メモの保存（メモリ） |
| `deploy/local/` | Docker Compose、nginx、`keycloak-setup.sh`（CIMD を有効化）、`cimd-policy.sh`、`defend.sh`、`seed.sh`、smoke テスト |
