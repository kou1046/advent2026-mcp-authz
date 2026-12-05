# 12/12 DCR の窓口を開けっ放しにして、攻撃者になって叩く

記事：https://qiita.com/kou1046/items/79512439bb847d7b16b8

Day 11 の構成を土台に、認可サーバーの DCR の窓口を**匿名で開けっ放し**にします（Day 4 でかけた Trusted Hosts のポリシーを外す）。さらに nginx の IP 制限も外した、いちばん無防備な素の状態です。この窓口を、攻撃者になって叩きます。攻撃者は「claude」を名乗り、戻り先を自分にしたクライアントを登録し、被害者 alice に罠の認可 URL を踏ませて、認可コードを奪い、alice になりすまして MCP を叩きます。

<p align="center"><img src="../../docs/12-12-dcr/images/register-no-identity.drawio.svg" alt="DCR の /register が名乗りを確かめないことを示す図。本物の claude と攻撃者が、どちらも client_name: claude で POST /register を送る。攻撃者は redirect_uris を https://evil.example/cb にしている。/register はトークンなしで誰でも叩けて、身元を見ずにどちらも登録する" width="640"></p>

## 動かす

Docker、make、jq、openssl、Go が要ります。手元（`127.0.0.1`）だけで完結します。

```sh
make up                 # 立ち上げて、realm を作り、DCR の窓口を匿名で開ける（alice のパスワードがここで表示される）
make seed               # alice に秘密のメモを仕込む（戦利品の中身）
make register           # 攻撃者になって /register を叩き、「claude」を名乗って登録 → 罠の認可 URL を出す
make clients            # realm のクライアントを数える（/register のたびに増える）
# ↑ が出した URL をブラウザで開き、alice でログイン・同意する。
#   戻り先（attacker.example）に飛べず、アドレスバーに ?code=... が丸見えになる。そのコードで ↓
make loot CODE=xxxx     # 奪ったコードをトークンに換えて、alice として MCP を叩く（なりすまし成立）
make block              # Day 4 の登録ポリシー（Trusted Hosts）を戻して、/register を塞ぐ
make logs               # 届いたリクエストのログを見る
make down               # 試し終わったら必ず止める（ログに残る code / token と .attacker.json を消す）
```

本物の claude.ai を繋ぐ「おまけ」を試すなら、`make tunnel`（トンネルを2本立てて外に出す）。

### 攻撃者の道具（`cmd/attacker`）

```sh
AS=... CB=... go run ./cmd/attacker register   # AS=認可サーバー（既定 http://127.0.0.1:8180/realms/mcp）、CB=戻り先（既定 https://attacker.example/callback）
go run ./cmd/attacker loot <認可コード>
```

`register` と `loot` の間は、`code_verifier` などを `.attacker.json` に置いて引き継ぎます。どれも curl で手でもできることを、まとめているだけです。

## Day 11 との違い

| 項目 | Day 11（静的登録） | Day 12（DCR 開けっ放し） |
|---|---|---|
| クライアントの作り方 | 提供者が手で1つ（`claude-ai`） | 誰でも `/register` で動的に作る |
| Trusted Hosts ポリシー | 残す（送り元・戻り先を claude.ai に縛る） | 消す（誰でも・どこへでも） |
| nginx の IP 制限 | あり（claude.ai の IP だけ） | なし（`/register` も誰でも叩ける） |
| 攻撃者 | 届かない | 正規の窓口から、自分で穴を開けられる |

## 構成

<p align="center"><img src="../../docs/12-12-dcr/images/architecture.drawio.svg" alt="claude.ai から MCP サーバーと Keycloak までの構成（Day 11 と同じ）に、攻撃者を足した図。nginx は IP 制限なしの素の状態で、/register も誰でも叩ける。攻撃者 mallory も同じトンネルから /register・/token を CLI で叩く" width="800"></p>

Day 11 と同じ（Cloudflare → cloudflared → nginx → MCP サーバー／Keycloak）。攻撃の本編は手元だけで完結し、トンネルは「おまけ」（本物の claude.ai を繋ぐ）でだけ使います。

| パス | 中身 |
|---|---|
| `cmd/mcp/` | MCP サーバー本体（Day 11 のまま。トークンの署名・iss・aud・exp を確かめる） |
| `cmd/attacker/` | 攻撃者の道具（`register`／`loot`） |
| `internal/notes/` | メモの保存（メモリ） |
| `deploy/local/` | Docker Compose、nginx、`keycloak-setup.sh`（DCR を開ける）、`clients.sh`、smoke テスト |
