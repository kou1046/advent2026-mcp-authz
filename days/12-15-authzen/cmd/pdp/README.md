# 自作 PDP（スキーマ駆動）

AuthZEN Authorization API を話す最小の PDP。**OpenAPI を single source of truth** にして、
型とサーバー配線はコード生成、自分で書くのは**ポリシー判定だけ**にする。

## 構成

```
../../api/openapi.yaml ← 契約（AuthZEN subset）。ここが正。server も client も同じこれから生成。
cfg.yaml          ← oapi-codegen 設定（models + std-http-server + strict-server）
gen.go            ← go:generate（go generate ./cmd/pdp で pdp.gen.go を作る）
pdp.gen.go        ← 生成物。型・ルーター・StrictServerInterface。手で触らない。
main.go           ← 実装。StrictServerInterface を満たし、ポリシーを評価する。← ここだけ手書き
policy.yaml       ← 宣言的ポリシー（action → 必要な role）。実験2 で使う。
policy.base.yaml  ← 実験1（can_read / can_write だけ）
policy.schema.json← ポリシーの JSON Schema（検証用）
```

PEP 側（client）は `../../internal/authzen/`（生成の型＋client）と `../../internal/authz/`
（`PDP` interface と薄い adapter `httppdp.go`）。どちらも同じ `../../api/openapi.yaml` が元。

## 流れ

1. `openapi.yaml` に API を定義（subject / action / resource → decision）。
2. `go generate ./cmd/pdp` で `pdp.gen.go` を生成（型と `StrictServerInterface`）。
3. `main.go` で `AccessEvaluation` を実装。中身は「`policy.yaml` を見て、
   subject の role と action から decision を決める」だけ。
4. スキーマを変えたら 2 をやり直す。実装はインターフェースに追従する。

## 今日のポリシー（capability）

判断材料は **subject（role）と action** のみ。`resource` は受け取るが素性は見ない。

```text
can_read   ← role in {reader, writer, admin}
can_write  ← role in {writer, admin}
can_delete ← role == admin
```

これを `policy.yaml` に data として持ち、`make grow` で role→capability を足す。
PEP は `/.well-known/authzen-configuration` の向き先しか知らないので、同じ AuthZEN API を話す
別の PDP に差し替えても無改修（次回の OpenFGA 増築はこの線でやる）。
