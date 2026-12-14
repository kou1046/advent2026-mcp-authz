# 12/17 時間制限つき共有を、関係に条件を添えて解く（ABAC / OpenFGA Conditions）

記事：https://qiita.com/kou1046/items/76ac7b36dafd9ff77efe

[Day 16](https://qiita.com/kou1046/items/bd2470b2fe8ff5c2443f) の ReBAC ラボ（OpenFGA）に、**時間制限つきの共有**（ABAC）を足す増築です。「この note を◯秒だけ閲覧者として貸す」を、関係（`viewer`）はそのまま、**条件（`now < 期限`）を添えて**表します。新しいエンジンは足しません。OpenFGA の **Conditions** で、関係のタプルに条件を1つ付けるだけ。

<p align="center"><img src="../../docs/12-17-abac/images/story.drawio.svg" alt="ユーザーストーリー図。alice が note:n2 の owner。alice が carol に『note:n2 を 10秒だけ共有（viewer・期限つき）』。下に時間の流れ：左『期限内（〜10秒）：✓ carol は読める（一覧 [n2]）』→『10秒経過』→ 右（赤）『期限切れ（10秒〜）：✕ 見えない（一覧 []・点チェックも落ちる）』。" width="561"></p>
<p align="center"><b><i>alice が carol に note を10秒だけ貸す。期限内は読めて一覧にも出るが、10秒経つと黙って見えなくなる（点チェックも一覧も落ちる）</i></b></p>

Day 16 との違いは3点：
- `model.fga` に condition `non_expired_grant` を足し、`viewer` に `user with non_expired_grant` を許す。
- `share_note` に `for_seconds` を足すと、`grant_time`（共有した時刻）/ `grant_duration`（有効期間）を添えた条件つきタプルを書く。
- 判定（Check / ListObjects）のとき、PDP が「いま何時か」（`current_time`）を渡す。期限切れは点チェックも一覧も落ちる。

Day 15 の自作 PDP（AuthZEN）はそのまま玄関に残り、PEP（MCP）と AuthZEN の口は無改修。すべて手元（`127.0.0.1`）で完結します。

## 動かす

Docker、make、jq、openssl、Go が要ります。

```sh
make up        # OpenFGA・Postgres・Keycloak・PDP・MCP(PEP) を立ち上げる（ユーザー alice/bob/carol）
               # store "notes" と authorization model は MCP が起動時に OpenFGA へ用意する

make share     # alice が carol に note を「10秒だけ」viewer 共有する（期限つき＝ABAC）
               #   貸した直後は carol が読める。同じメモを使い回すので、期限切れ後に叩き直すと
               #   「残った古いタプルと二重書き込みにならないか」も見られる（share_note が先に消して書く）
make exp       # carol が自分の見れるメモを読む（read-only）。時間をおいて叩き直すと結果が変わる
               #   期限内＝読める／期限切れ＝点チェックも一覧も落ちる（判定のたび PDP が current_time を渡す）

make logs      # MCP → PDP → OpenFGA の流れをログで見る（eval / search の now= もここ）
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
    define viewer: [user, user with non_expired_grant, team#member] or editor

condition non_expired_grant(current_time: timestamp, grant_time: timestamp, grant_duration: duration) {
  current_time < grant_time + grant_duration
}
```

`or editor` / `or owner` が継承（owner は editor でも viewer でもある）、`team#member` が group（チームのメンバー全員を viewer に）。判定はこの関係だけで決まり、メモ本体は見ません。関係のタプル（`note:1#owner@alice` など）は作成・共有のときにアプリが書きます。

Day 17 で足したのが `viewer` の `user with non_expired_grant` と、その条件 `non_expired_grant`（ABAC / Conditions）。期限つき共有では、`viewer` のタプルに `grant_time` / `grant_duration` を添えて書き（`share_note` の `for_seconds`）、判定のとき PDP が `current_time` を渡す。`current_time < grant_time + grant_duration` が崩れた瞬間、同じ関係でも通らなくなる＝期限切れです。
