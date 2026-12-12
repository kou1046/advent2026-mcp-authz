# MCP サーバー（PEP）の配線

本体は [Day 7](https://qiita.com/kou1046/items/15c81d7decf9dddd874e) の MCP サーバーが土台。
判断は PDP に外注し、MCP は「聞いて従う」PEP に徹する。今日はリソース単位（ReBAC）なので、
口が2つ（点チェックと一覧）になり、関係のタプルを書くのも MCP の仕事になる。

依存：`internal/authz`（`PDP` interface・`Guard`・型）、`internal/authzen`（生成 client/型）、
`internal/fga`（OpenFGA へのタプル書き込み）。

## ① PDP を用意する（discovery で swap 可能）

```go
pdp := authz.NewHTTPPDP(env("PDP_DISCOVERY", "http://127.0.0.1:9200/.well-known/authzen-configuration"), "")
```

`-pdp`（discovery URL）を変えるだけで PDP の差し替え。discovery から評価・検索の両エンドポイントを知る。

## ② トークン検証層で subject を context に積む

Day 6/7 のトークン検証（署名・iss・aud・exp）を通したあと、`preferred_username` を取り出して積む。
今日は role を見ない。この名前がそのまま OpenFGA の `user:<名前>` になる。

```go
sub := authz.UserSubject(username) // alice / bob / carol
ctx = authz.WithSubject(ctx, sub)
```

## ③ OpenFGA の store を起動時に用意する

store "notes" と authorization model を MCP が1回だけ用意する（PDP はこれを名前で引き当てる）。

```go
fgaClient, _ := fga.New(env("FGA", "http://openfga:8080"))
_ = fgaClient.EnsureStore(ctx)
```

## ④ ツールごとに、点チェック（Check）か一覧（Search）か、タプル書き込みを行う

「ツール名 → action」の対応表（＝どのツールに何の関係が要るかの宣言）を `Guard` に渡す。

```go
guard := authz.NewGuard(pdp, map[authz.ToolName]authz.ActionName{
    authz.ToolReadNote:   authz.CanRead,
    authz.ToolWriteNote:  authz.CanWrite,
    authz.ToolDeleteNote: authz.CanDelete,
    authz.ToolShareNote:  authz.CanShare,
})
```

ツールの中では：

- `read_note`（id なし）：`guard.Search` で「読める id」をもらってから、その本体だけ取る（一覧）。
- `read_note`（id あり）/ `write_note`（id あり）/ `delete_note` / `share_note`：`guard.Check` で点チェックしてから本処理（check-first）。
- `write_note`（id なし＝作成）：誰でも作れる（関係の判定なし）。作成後、`fga.Write` で owner タプルを書く。
- `share_note`：owner を確認（can_share）してから、`fga.Write` で相手に viewer/editor タプルを書く。

## まとめ

- 認可の判断は PDP（裏は OpenFGA）、強制は PEP（この Guard）。判断を替えても MCP は無改修、PDP を替えても PEP は無改修。
- 関係の「判定」は PDP 経由、関係の「書き込み」は作成・共有のとき MCP が OpenFGA に直接。メモ本体（Postgres）と関係（OpenFGA）の二重管理。
