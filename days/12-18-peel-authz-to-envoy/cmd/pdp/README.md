# 自作 PDP（AuthZEN を喋る OpenFGA の proxy）

AuthZEN Authorization API を話す最小の PDP。**OpenAPI を single source of truth** にして、
型とサーバー配線はコード生成、自分で書くのは**受けた AuthZEN を OpenFGA に流す**ところだけ。

## 構成

```
../../api/openapi.yaml ← 契約（AuthZEN subset：evaluation ＋ search/resource）。server も client も同じこれから生成。
cfg.yaml          ← oapi-codegen 設定（models + std-http-server）
gen.go            ← go:generate（go generate ./cmd/pdp で pdp.gen.go を作る）
pdp.gen.go        ← 生成物。型・ルーター・ServerInterface。手で触らない。
main.go           ← 実装。ServerInterface を満たし、OpenFGA に流す。← ここだけ手書き
```

OpenFGA へのアクセスは `../../internal/fga`（Go SDK の薄いラッパー）。

## 流れ

1. `openapi.yaml` に口を定義（evaluation＝点チェック、search/resource＝一覧）。
2. `go generate ./cmd/pdp` で `pdp.gen.go` を生成（型と `ServerInterface`）。
3. `main.go` で実装：
   - `AccessEvaluation` → OpenFGA の **Check**（action→relation、`note:<id>` を object に）。
   - `AccessSearchResource` → OpenFGA の **ListObjects**（逆引き。`note:1` などを返す）。
4. store "notes" と authorization model は MCP が起動時に用意する。PDP は初回アクセスで
   その store を名前で引き当てる（`fga.Resolve`）。まだ無ければ 500＝PEP は fail-closed。

## 今日の対応（action → relation）

判断は OpenFGA の関係だけ。`resource.id` が object（`note:<id>`）になる。

```text
can_read   → viewer
can_write  → editor
can_delete → owner
can_share  → owner
```

モデル側で `editor ⊃ viewer`・`owner ⊃ editor` なので、owner は write も read も通る。
PDP はこの対応で流すだけで、判断ロジックは持たない（＝AuthZEN を喋る OpenFGA の薄い proxy）。
