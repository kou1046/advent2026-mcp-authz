# 12/15 ツールの「できる／できない」を、AuthZEN で PDP に外注する

記事：https://qiita.com/kou1046/items/057f506ac2f959e09589

MCP のツール（`read_note` / `write_note` / `delete_note`）の **capability 認可**（誰がどの操作をしていいか）を、アプリの中の `if` から **AuthZEN Authorization API** で外の PDP に切り出します。MCP は「この操作していい？」を PDP に聞いて従うだけの **PEP** に徹し、判断は **PDP**（宣言的ポリシー）に集約します。メモを取りに行く前に聞く（check-first）。

すべて手元（`127.0.0.1`）で完結します。owner 絞り（どのメモが自分のか）は [Day 7](https://qiita.com/kou1046/items/15c81d7decf9dddd874e) の SQL のまま。resource レベルの認可は次回。

<p align="center"><img src="../../docs/12-15-authzen/images/sequence.drawio.svg" alt="read_note / write_note のシーケンス図。ユーザーが ① seed で認可サーバー（Keycloak）にログインして role 付きトークンをもらい、② そのトークンで MCP サーバー（PEP）の write_note を呼ぶ。MCP は、メモを触りに行く前に ③ PDP に『can_write していい？』（subject の role と action）を聞き、decision: true をもらってから、④ 許可されたら Postgres のメモを読む／書き、⑤ 結果を返す（false なら弾く）。PDP の上には policy.yaml（can_read←reader/writer/admin など）が点線『見て判断』で添えてあり、PDP はそれを見て decision を決める。吹き出しで MCP が『メモを触りに行く前に、PDP に聞くで』と言っている。" width="720"></p>
<p align="center"><b><i>read_note / write_note の流れ。MCP（PEP）は、メモを触りに行く前にまず PDP に聞き（③）、許可されてからメモを読む／書く（④）。これが check-first</i></b></p>

## 動かす

Docker、make、jq、openssl、Go が要ります。

```sh
make up        # Keycloak・PDP・MCP(PEP)・Postgres を立ち上げる（reader / writer / admin を用意）
               # PDP の初期ポリシーは policy.base.yaml（can_delete の rule はまだ無い）

make exp       # 3人が read / write / delete を試す。PDP の許可／拒否を見る
               #   reader：read だけ ✓ ／ writer：read・write ✓ ／ delete は全員 ✗

make grow      # policy.yaml に差し替えて PDP だけ再起動（can_delete ← admin が生える）。MCP は無改修
make exp       # もう一度。admin の delete だけ ✓ に変わる

make logs      # MCP → PDP の評価（subject の role / action と decision）をログで見る
make down      # 片づけ（realm とパスワードは作り直しなので消える）
```

`make exp` は同じコマンドで、間に `make grow` を挟むかどうかだけが違います。ポリシー（YAML）に rule を1つ足すだけで結果が変わり、MCP（PEP）のコードは1行も触りません。

## 構成

```
  reader / writer / admin ─(seed に ID/パスワードを渡してトークン取得)→ Keycloak（issuer = 127.0.0.1:8180）
  MCP サーバー（PEP）─ tools/call の前に ─▶ PDP（AuthZEN）に「この操作していい？」
      - PDP は自作 Go（pdp:9200）。判断は POLICY_FILE の宣言的ポリシー（role）だけ
      - PEP は PDP の discovery URL（-pdp）しか知らない。別の AuthZEN PDP に向ければ MCP 無改修で差し替わる
  MCP ─ 許可後にだけ ─▶ Postgres（メモ。持ち主は iss+sub で絞る＝Day 7 のまま）
```

| パス | 中身 |
|---|---|
| `cmd/pdp/` | 自作 PDP（AuthZEN）。OpenAPI から型・ルーターを生成（oapi-codegen）、手書きはポリシー評価だけ。`policy.base.yaml`（実験1）／`policy.yaml`（grow 後） |
| `cmd/mcp/` | MCP サーバー（PEP）。tools/call の dispatcher を `Guard` で包み、ツール名→action の対応表で PDP に聞く。トークン検証（iss/aud/exp/署名）は Day 6、owner 絞りは Day 7 のまま |
| `cmd/exp/` | 実験ドライバ。reader / writer / admin でログインし、各ツールを叩いて PDP の許可／拒否を出す |
| `internal/authz/` | `PDP` interface・`Guard` middleware・型・AuthZEN over HTTP の薄い adapter（`httppdp.go`）。fail-closed |
| `internal/authzen/` | `api/openapi.yaml` から生成した AuthZEN の型／client |
| `internal/policy/` | 宣言的ポリシー（action → 必要 role）の読み込みと評価。純 Go、単体テスト可 |
| `internal/notes/` | メモの保存（Postgres・sqlc）。read / write / delete を owner（iss+sub）で絞る |
| `api/openapi.yaml` | AuthZEN subset の契約。server も client もここから生成 |
| `deploy/local/` | Docker Compose、`keycloak-setup.sh`（realm・ロール reader/writer/admin・ユーザー・audience mapper） |

## 今日のポリシー（capability）

判断材料は **subject（role）と action** だけ。`resource` は受け取るが素性（owner 等）は見ない＝capability レベル。

```text
# policy.base.yaml（実験1）        # policy.yaml（grow 後）
can_read  ← reader/writer/admin   can_read   ← reader/writer/admin
can_write ← writer/admin          can_write  ← writer/admin
                                  can_delete ← admin   # ← これを足すだけ
```

capability は Keycloak の **realm role** で配ります（scope はユーザー単位にできず自己昇格の穴があるため）。PEP は `/.well-known/authzen-configuration` の向き先しか知らないので、同じ AuthZEN API を話す別の PDP に差し替えても無改修（次回の OpenFGA 増築はこの線でやる）。
