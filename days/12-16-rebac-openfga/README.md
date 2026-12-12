# 12/16 「このリソースだけ」の認可を、関係で解く（ReBAC / OpenFGA）

記事：[docs/12-16-rebac-openfga](../../docs/12-16-rebac-openfga/article.md)（Qiita 公開後にリンクを差し替え）

メモの共有（オーナー／編集者／閲覧者）のような **リソース単位の認可** を、**関係（ReBAC）** で解きます。関係のタプル（`note:1#owner@alice` など）を **OpenFGA** に持たせ、判断は関係だけで答える。メモ本体を取りに行く前に聞ける（check-first）。

[Day 15](https://qiita.com/kou1046/items/057f506ac2f959e09589) の自作 PDP（AuthZEN）はそのまま玄関に残し、その裏に OpenFGA を足す増築です。PEP（MCP）と AuthZEN の口は無改修で、PDP の中身だけが「関係を OpenFGA に聞く薄い proxy」に変わります。前回の role 判定（reader/writer/admin）は今回は使いません。すべて手元（`127.0.0.1`）で完結します。

口は AuthZEN の2つ：
- Access Evaluation（点チェック）→ OpenFGA の **Check**（`read_note`（id あり）/ `write_note`（id あり）/ `delete_note` / `share_note`）
- Resource Search（一覧）→ OpenFGA の **ListObjects**（`read_note`（id なし））

<p align="center"><img src="../../docs/12-16-rebac-openfga/images/build-seq.drawio.svg" alt="Day 16 のシーケンス図。参加者は alice・MCP サーバー（PEP）・自作 PDP・OpenFGA。点チェック（write_note）は Evaluation→OpenFGA Check、一覧（read_note）は Search→OpenFGA ListObjects。前回の PDP の裏に OpenFGA を置き、どちらの口も関係で判断する。" width="720"></p>
<p align="center"><b><i>点チェックは Evaluation→OpenFGA Check、一覧は Search→OpenFGA ListObjects。前回の PDP の裏に OpenFGA を置き、どちらの口も関係で判断する</i></b></p>

## 動かす

Docker、make、jq、openssl、Go が要ります。

```sh
make up        # OpenFGA・Postgres・Keycloak・PDP・MCP(PEP) を立ち上げる（ユーザー alice/bob/carol）
               # store "notes" と authorization model は MCP が起動時に OpenFGA へ用意する

make exp       # alice がメモを作り、bob に共有する。関係で許可／拒否が決まるのを見る
               #   bob：共有された1件だけ一覧に出て読める、書けない（viewer）／ carol：何も見えない
               #   editor に昇格すると bob も書ける／ delete はオーナーだけ

make logs      # MCP → PDP → OpenFGA の流れをログで見る（Evaluation→Check、Search→ListObjects）
make down      # 片づけ（memory datastore なので関係タプルも消える）
```

## 構成

```
  alice / bob / carol ─(seed に ID/パスワードを渡してトークン取得)→ Keycloak（issuer = 127.0.0.1:8180）
  MCP サーバー（PEP）─ tools/call の前に ─▶ PDP（AuthZEN）に「この操作していい？」／「読めるのはどれ？」
      - PDP は自作 Go（pdp:9200）。中身は OpenFGA への Check / ListObjects＝薄い proxy
      - 判定は全部 PDP の裏の OpenFGA（openfga:8080）が、関係だけで答える
  MCP ─ 作成・共有のとき ─▶ OpenFGA に関係タプルを直接 Write（owner / viewer / editor）
  MCP ─ 許可後にだけ ─▶ Postgres（メモ本体。id で引くだけ。持ち主や共有先は OpenFGA 側）
```

| パス | 中身 |
|---|---|
| `cmd/pdp/` | 自作 PDP（AuthZEN）。OpenAPI から型・ルーターを生成（oapi-codegen）、手書きは「受けた AuthZEN を OpenFGA の Check / ListObjects に流す」ところだけ |
| `cmd/mcp/` | MCP サーバー（PEP）。点チェックは `Guard` 経由で PDP に聞き、一覧は PDP の Search を使う。作成で owner、共有で viewer/editor のタプルを OpenFGA に書く。トークン検証（iss/aud/exp/署名）は Day 6 のまま |
| `cmd/exp/` | 実験ドライバ。alice/bob/carol でログインし、作成・共有・読み書き・削除を叩いて許可／拒否を出す |
| `internal/fga/` | OpenFGA（Go SDK）の薄いラッパー。Check / ListObjects / Write と、store "notes" と model の用意（EnsureStore / Resolve） |
| `internal/authz/` | `PDP` interface（Evaluate / Search）・`Guard`・AuthZEN over HTTP の adapter（`httppdp.go`）。fail-closed |
| `internal/authzen/` | `api/openapi.yaml` から生成した AuthZEN の型／client |
| `internal/notes/` | メモ本体の保存（Postgres・sqlc）。id で取得・作成・更新・削除、一覧は id の配列で引く |
| `api/openapi.yaml` | AuthZEN subset の契約（evaluation ＋ search/resource）。server も client もここから生成 |
| `deploy/local/` | Docker Compose、`keycloak-setup.sh`（realm・ユーザー alice/bob/carol・audience mapper） |

## 今日の関係（authorization model）

OpenFGA の DSL。action→relation は `can_read→viewer` / `can_write→editor` / `can_delete→owner` / `can_share→owner`。

```
type user
type team
  relations
    define member: [user]
type note
  relations
    define owner:  [user]
    define editor: [user] or owner
    define viewer: [user, team#member] or editor
```

`or editor` / `or owner` が継承（owner は editor でも viewer でもある）、`team#member` が group（チームのメンバー全員を viewer に）。判定はこの関係だけで決まり、メモ本体は見ません。関係のタプル（`note:1#owner@alice` など）は作成・共有のときにアプリが書きます。
