# MCP サーバー（PEP）の配線

本体は [Day 7](https://qiita.com/kou1046/items/15c81d7decf9dddd874e) の MCP サーバーが土台。
足すのは**認可の配線3点だけ**。判断は PDP に外注し、MCP は「聞いて従う」PEP に徹する。

依存：`internal/authz`（`PDP` interface・`Guard` middleware・型）、`internal/authzen`（生成 client/型）。

## ① PDP を用意する（discovery で swap 可能）

```go
pdp, err := authz.NewHTTPPDP(ctx,
    env("PDP_DISCOVERY", "http://127.0.0.1:9200/.well-known/authzen-configuration"),
    "", // PEP→PDP の bearer（要るなら）
)
if err != nil { log.Fatal(err) }
```

- `-pdp`（discovery URL）を変えるだけで **PDP の差し替え**。コードは無改修。
  - 自作：`http://pdp:9200/.well-known/authzen-configuration`
  - 同じ AuthZEN API を話す別 PDP に向ければそのまま乗る。

## ② トークン検証層で subject を context に積む

Day 6/7 のトークン検証（署名・iss・aud・exp）を通したあと、role を取り出して積む。
middleware はトークン形式を知らない（疎結合）。

```go
sub := authz.UserSubject(
    claims.Sub,
    authz.AsRoles(claims.Roles), // トークンの []string → 型付き
)
ctx = authz.WithSubject(ctx, sub)
```

## ③ tools/call の dispatcher を Guard で包む

「ツール名 → action」の対応表（＝どのツールに何の権限が要るかの宣言）を渡す。
ここを全 tools/call が通るので、ツールを足しても強制を書き忘れようがない。

```go
guard := authz.NewGuard(pdp, map[authz.ToolName]authz.ActionName{
    authz.ToolReadNote:   authz.CanRead,
    authz.ToolWriteNote:  authz.CanWrite,
    authz.ToolDeleteNote: authz.CanDelete,
})

// 本来の dispatcher（tools/call を name で分岐して実行）を包む。
dispatch = guard.RequirePolicy(dispatch)
```

`RequirePolicy` の中でやること（＝シーケンス図の ③〜⑤）：

1. 対応表から action を引く（無ければ `ErrForbidden`＝fail-closed）
2. context の subject（role）と action で **PDP に聞く**（`authz.Allow`、取れたときだけ true）
3. 許可されたら本処理（`next`）を呼ぶ＝**メモ取得は許可後**（check-first）
4. `ErrForbidden` は MCP が「できません」としてユーザーに返す（`owner` 絞りは Day 7 の SQL のまま）

## まとめ

- 変えるのは上の3箇所だけ。ツールの中身（read_note / write_note の本処理）は無改修。
- 認可の判断は PDP（宣言ポリシー）、強制は PEP（この Guard）。判断を変えても MCP は無改修、
  PDP を替えても PEP は無改修。
