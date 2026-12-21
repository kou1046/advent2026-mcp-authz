# Day 20 — MCP gateway を自作してみる

記事：https://qiita.com/kou1046/items/58d18afafb26df01ac4c

Day 18（検証・PEP）と Day 19（token exchange）で Envoy に剥がした部品を、クライアントの手前の1台に寄せ、2台の MCP サーバーを1つに束ねる「MCP gateway」を自作する。検証と PEP は Envoy に残し、tools/list の集約と相手ごとの token exchange は、MCP を話す **集約サーバー**（Go）が持つ。クライアントからは、これが1台の MCP サーバーに見える。

<p align="center"><img src="../../docs/12-20-build-mcp-gateway/images/final-topology.drawio.svg" alt="構成図。クライアントが aud=gateway のトークンで Envoy に繋ぐ。点線枠「MCP Gateway」が Envoy と集約サーバーを囲む。Envoy は検証（jwt_authn）と PEP（ext_authz→PDP）をやり、認可サーバー（JWKS）と PDP を呼ぶ。下の集約サーバーが tools/list マージ・tools/call 振り分け・token exchange をやり、MCP サーバー A・B へ aud=mcp-a / aud=mcp-b に付け替えて渡す。" width="560"></p>

- issuer（認可サーバー `:9000`）：`aud=gateway` のユーザートークンを発行。相手宛てに `aud` を付け替える `/exchange` も持つ（RFC 8693 の自作簡略版）。
- Envoy（`:10000`）：検証（`jwt_authn`）と PEP（`ext_authz`→PDP）。通ったものだけ集約サーバーへ流す。
- PDP（`:9200`）：tool 単位の判定（この tool を呼んでいいか）。
- 集約サーバー（aggregator `:9400`、今回の肝）：2台の `tools/list` をマージし、`tools/call` を接頭辞（`a__` / `b__`）で振り分け、backend ごとに token exchange。クライアントから見れば MCP サーバー、A・B から見ればクライアント。
- MCP サーバー A・B（`:9500`）：自分宛て（`aud=mcp-a` / `aud=mcp-b`）のトークンだけ受け付ける。同じバイナリ、env だけ違う。

## 動かす

Docker、make、Go が要ります。

```sh
make up    # issuer・Envoy・PDP・集約サーバー・mcp-a・mcp-b を起動
make exp   # 実験：alice（途中から bob）で Envoy 経由で gateway を叩き、①〜⑧を出力
make logs  # 集約サーバーの tools/list マージ・tools/call の from_aud→to_aud・cached、Envoy・PDP・MCP
make down  # 全部停止
```

## 実験で見えること（`make exp`）

| # | 操作 | 結果 | 何が起きたか |
|---|------|------|--------------|
| ① | alice がログイン | `aud`=gateway | gateway 宛てのトークン |
| ② | initialize | 200 ✓ | 検証・PEP を通って集約サーバーへ |
| ③ | tools/list | 200 ✓ | A・B の tool がマージされ `a__read_note` / `b__read_note` の1リストに（1台に見える） |
| ④ | tools/call `a__read_note` | 200 ✓ | A へ振り分け。届いたトークンは `aud=mcp-a` に付け替え |
| ⑤ | tools/call `b__read_note` | 200 ✓ | B へ振り分け。`aud=mcp-b` に付け替え |
| ⑥ | もう一度 `a__` / `b__` | 200 ✓ | 集約サーバーのキャッシュが効く（ログ `cached=true`、認可サーバーに行かない） |
| ⑦ | トークン無し | **401** | Envoy の `jwt_authn` で拒否。集約サーバーまで届かない |
| ⑧ | bob で `b__read_note` | **403** | Envoy の `ext_authz`→PDP で拒否（bob には `b__read_note` だけ deny）。bob でも `a__read_note` は 200 |
