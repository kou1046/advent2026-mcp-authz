# 12/14 受け取ったトークンを下流に横流しすると、どこまで越境するか（token exchange で直す）

記事：https://qiita.com/kou1046/items/03c55661366e0f2ad3c3

MCP サーバーが、受け取った alice のトークン（`aud`=mcp-server）を下流 API にそのまま横流し（Token Passthrough）するとどうなるかを、攻撃者視点で確かめます。乗っ取られた下流からトークンを1枚盗み、他の下流に使い回して「横移動（lateral movement）」が成立するのを見ます。そのあと、Keycloak の **standard token exchange（RFC 8693）** で下流宛てにトークンを切り直すと、盗まれても越境が1枚に絞られることを確かめます。

すべて手元（`127.0.0.1`）で完結します。

<p align="center"><img src="../../docs/12-14-token-exchange/images/passthrough.drawio.svg" alt="横流しが攻撃者に刺さる図。MCP サーバーが alice のトークン（aud=MCP）を書き換えずに下流 API A へ横流しし、乗っ取られた A から攻撃者 mallory が有効な alice トークンを1枚入手する。mallory はその同じトークンを下流 B・C・…・Z に使い回し、どれも aud を見ないので alice として通る＝横移動（lateral movement）" width="640"></p>

## 動かす

Docker、make、jq、openssl、Go が要ります。

```sh
make up                 # Keycloak・MCP・下流 A/B/C を立ち上げて realm を入れる（alice のパスワードが表示される）
                        # 既定は「丸腰」：MCP=passthrough ／ 下流は aud 無検証

# 実験1：横流しで越境する（make up のまま＝丸腰）
make attack             # 乗っ取った A からトークンを1枚盗み、A/B/C に使い回す → 3/3 で通る（横移動）

# 中間：下流が aud を見れば、横流しはそもそも動かない
make half               # 下流だけ aud 検証に（MCP は passthrough のまま）
make attack             # MCP → A が 401。横流しが機能しない（0/3）

# 実験2：token exchange で止める
make fixed              # MCP=exchange ／ 下流=aud 検証 に切り替える
make attack             # 盗んだのは aud=downstream-a のトークン → A は通るが B・C は 401（封じ込め）

make logs               # 下流に届いたトークンの aud と、通った/弾かれたをログで見る
make down               # 止める（realm とパスワードは作り直しなので消える）
```

`make half`／`make fixed` で状態を切り替えられます（丸腰に戻すなら `make up`）。

### 3つの状態

| 状態 | MCP の渡し方 | 下流の検証 | 盗んだトークンの aud | 使い回しの結果 |
|---|---|---|---|---|
| 実験1（`make up` のまま） | passthrough（aud=mcp-server のまま） | aud を見ない | `mcp-server` | A・B・C すべてで通る＝横移動 |
| 中間（`make half`） | passthrough | aud を検証 | `mcp-server` | MCP → A も 401。横流しが機能しない |
| 実験2（`make fixed`） | exchange（aud=downstream-a に取り替え） | aud を検証 | `downstream-a` | A だけ通り、B・C は 401＝封じ込め |

token exchange 後のトークンは `sub`=alice のまま・`aud` が `downstream-a` に切り替わり・`azp` が `mcp-server`（＝交換を要求した MCP）になります。`act` は Keycloak の standard token exchange では付きません（委譲の鎖を残す Token Exchange Delegation は Preview 機能）。

## 構成

```
  alice ─(seed に ID/パスワードを直接渡してトークン取得)→ Keycloak（issuer = 127.0.0.1:8180）
  MCP サーバー ─ read_remote(service) ─▶ 下流 API A / B / C
      passthrough : 受け取った aud=mcp-server をそのまま
      exchange    : 認可サーバーで aud=downstream-x に取り替えてから
  下流 A = 乗っ取られ役（受け取ったトークンを /_stolen で攻撃者に渡す）／ B・C = 正直者
```

| パス | 中身 |
|---|---|
| `cmd/mcp/` | MCP サーバー本体。`-mode passthrough/exchange` で下流への渡し方を切り替える（`remote.go` が token exchange） |
| `cmd/downstream/` | 下流 API（社内 API・ストレージの見立て）。`-check-aud` で aud 検証の ON/OFF、`-leak` で乗っ取られ役 |
| `cmd/attacker/` | 攻撃者。乗っ取った A からトークンを盗み、A/B/C に使い回して結果を表に出す |
| `internal/jwtverify/` | トークン検証（署名・iss・exp・任意で aud）。MCP と下流で共有 |
| `internal/notes/` | メモの保存（`read_note`/`write_note` 用。token exchange の本筋には使わない） |
| `deploy/local/` | Docker Compose、`keycloak-setup.sh`（realm・confidential な mcp-server・下流クライアント・audience mapper） |

### Keycloak の設定（`keycloak-setup.sh`）

- `mcp-server`：confidential クライアント。**Standard token exchange** を ON（`standard.token.exchange.enabled`）。交換の要求側。
- `downstream-a/b/c`：下流 API のクライアント（＝ audience の識別子）。
- `mcp-audience`：alice のトークンに `aud=mcp-server` を足す（交換の subject_token は要求側 MCP を aud に含む必要がある）。
- `downstream-auds`：`aud=downstream-a/b/c` を足す（mcp-server の既定スコープ）。交換時に `audience=downstream-a` を指定して1枚に絞る。

standard token exchange（V2）は Keycloak 26.2 以降（ラボは 26.6）でデフォルト有効なので、`--features` は要りません。
