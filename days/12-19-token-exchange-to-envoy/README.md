# Day 19 — token exchange を Envoy(gateway) に剥がす

記事：https://qiita.com/kou1046/items/7465bd5563eb97a136fb

12/14 では MCP サーバーが自分で認可サーバーに頼んでいた **token exchange（RFC 8693）** を、MCP と下流のあいだに立てた **Envoy(gateway)** に移す。MCP は、受け取ったトークンを付けたまま出すだけ。下流に届くころには、gateway が下流宛てのトークンに付け替えている。

土台は 12/14 のラボ（Keycloak・MCP・下流 A/B/C）。足したのは Envoy と交換アダプタの2つ。

<p align="center"><img src="../../docs/12-19-token-exchange-to-envoy/images/lab-arch.drawio.svg" alt="構成図。クライアント→MCP→①→Envoy(gateway, ext_authz)→④→下流 A・B・C。Envoy→②→交換アダプタ→③→Keycloak。MCP から下流への直通の線は無い。Envoy と交換アダプタが gateway としてまとまっている。" width="633"></p>

- MCP：`read_remote` は、`aud`=mcp-server のトークンを付けたまま gateway へ出す。交換のコードも、secret も、token endpoint も持たない。
- Envoy(gateway `:10001`)：`/a/`・`/b/`・`/c/` で下流 A・B・C に振り分ける。手前の `ext_authz` で交換アダプタに聞き、返ってきた `Authorization` で元のヘッダーを上書きする。
- 交換アダプタ(`exchanger :9300`)：Envoy 本体に RFC 8693 のフィルターが無いので、交換そのものはここ。Keycloak に頼み、ユーザー×相手ごとに期限までキャッシュする。交換用の client（`gateway`）と secret はここが持つ。
- 下流 A・B・C：`aud` を検証する。自分宛てでなければ 401。

## 動かす

Docker、make、jq、openssl、Go が要ります。

```sh
make up        # Keycloak・MCP・gateway・交換アダプタ・下流 A/B/C を起動して realm を入れる
make exp       # 実験：alice として MCP の read_remote で下流 A・B・C を読む
make logs      # 交換アダプタが何を何に付け替えたか、下流に届いた aud は何か
make down      # 全部停止
```

## 実験で見えること（`make exp`）

| # | 操作 | 結果 | 何が起きたか |
|---|------|------|--------------|
| ① | alice がログイン | `aud`=mcp-server, gateway | MCP 宛てのトークン |
| ② | そのトークンを下流 A に直接 | **401** | 下流は `aud` を見る。付け替えなしでは通らない |
| ③ | MCP の `read_remote` で A・B・C | 200 ✓ ×3 | MCP は付けたまま出しただけ。A に届いたのは `aud`=downstream-a、`azp`=gateway、`sub` は alice のまま。交換 +3 |
| ④ | もう一度、同じ3つ | 200 ✓ ×3 | 交換 +0、キャッシュ +3。認可サーバーまで行っていない |
| ⑤ | gateway にトークン無し／偽トークン | **401**／**403** | 交換できないものは、下流に出さない |

## 壊してみる

```sh
make outage    # 交換アダプタを止める → make exp の③が 403（fail-closed。付け替え前のトークンは下流に出ない）
make recover   # 戻す

make no-aud    # alice のトークンの aud から gateway を外す → ③が 403
               # Keycloak：「Client is not within the token audience」
make kc        # 戻す

make no-cache  # 交換アダプタのキャッシュを切る → ④でも交換 +3
make up        # 戻す
```

`make no-aud` が、やってみて分かったこと。Keycloak の standard token exchange は、交換を頼むクライアントが `subject_token` の `aud` に入っていないと断る。交換を MCP から gateway に移すと、頼む人が `mcp-server` から `gateway` に変わるので、ユーザーのトークンの `aud` に `gateway` も入れておく必要がある（`deploy/local/keycloak-setup.sh` の `audience-gateway`）。
