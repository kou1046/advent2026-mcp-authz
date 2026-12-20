# Day 18 — 認可を Envoy(sidecar) に剥がす

記事：https://qiita.com/kou1046/items/2b621d92507b2da8ba0d

これまでアプリ(MCP)の中にあった **JWT 検証** と **PEP（通していいかを PDP に聞いて弾く点チェック）** を、
アプリの手前に置いた **Envoy(sidecar)** に移す。アプリは Envoy が渡す「誰からの認可済みリクエストか」を
信じて、本来の仕事（ビジネス）だけをやる。

```
クライアント ─(Bearer JWT)→ Envoy(:10000) ─▶ MCP(:8080)
                              │
          ┌── jwt_authn ──────┤  JWKS で署名・aud・iss・exp を検証。sub を x-mcp-user に起こす
          │   (検証)          │
          └── ext_authz ──────┤  body ごと PDP に聞く（with_request_body）。2xx 通過 / それ以外は弾く
              (PEP)           │        │
                              ▼        ▼
                             MCP      PDP(:9200)  ─▶ OpenFGA(:8082)
                         x-mcp-user を   /ext_authz（Envoy 用アダプタ）
                         信じるだけ      /access/v1（AuthZEN。一覧の id 絞りに使う）
```

- **検証(jwt_authn)** と **PEP(ext_authz)** は Envoy の中。アプリにはもう無い。
- トークンは軽量 **issuer(:9000)** が発行（RS256・JWKS）。Keycloak の代わり。`GET /token?sub=<名前>`。
- 関係タプル（owner / viewer / editor）は **OpenFGA** が持つ（Day 16/17 と同じ）。期限つき共有（ABAC）もそのまま。
- **残るもの**：一覧 `read_note`（id 省略）の「読める id だけ返す」絞り込みは、object 単位なので
  アプリに残り、PDP の `/access/v1`（AuthZEN Resource Search → OpenFGA ListObjects）に聞く。

## 動かす

```sh
make up     # issuer・OpenFGA・Postgres・PDP・MCP・Envoy を起動（初回はビルドあり）
make exp    # 実験：issuer からトークンをもらい、Envoy 越しに MCP を叩く
make logs   # envoy / mcp / pdp / openfga / issuer のログ
make token SUB=alice   # 手でトークンが欲しいとき
make down   # 全部停止（memory datastore なので関係タプルも消える）
```

## 実験で見えること（`make exp`）

結果は「どこで落ちたか」を HTTP ステータスで読む。

| # | 操作 | 結果 | どこで |
|---|------|------|--------|
| ① | alice が write_note（作成） | 200 ✓ | 通過（作成は誰でも＝owner になる） |
| ② | alice が自分のメモを read | 200 ✓ | 通過 |
| ③ | トークン無しで read | **401** | Envoy **jwt_authn**（検証）で拒否。アプリに届かない |
| ④ | 偽トークンで read | **401** | 同上（署名が合わない） |
| ⑤ | bob が alice のメモを read | **403** | Envoy **ext_authz→PDP**（判定）で拒否 |
| ⑥ | bob が alice のメモを write | **403** | 同上（editor でない） |
| ⑦ | alice が bob に viewer 共有 → bob が read | 200 ✓ | 関係が増え、PDP の判定が反転 |
| ⑧ | alice が一覧 read | 200 ✓ `[n2]` | 読める id だけ返る（フィルタはアプリ側に残る） |

ポイントは **③④（401）と ⑤⑥（403）がアプリまで届いていない**こと。検証も点チェックも、
アプリのコードからは消えて、手前の Envoy で終わっている。PDP のログに判定が出る：

```
ext_authz user=user:alice tool=read_note  action=can_read(viewer)  object=note:n2 -> ALLOW
ext_authz user=user:bob   tool=read_note  action=can_read(viewer)  object=note:n2 -> DENY
ext_authz user=user:bob   tool=write_note action=can_write(editor) object=note:n2 -> DENY
```

## 12-17 からの変更点

- `deploy/local/envoy.yaml`（新規）… jwt_authn ＋ ext_authz(http_service, with_request_body)。
- `cmd/issuer`（新規）… 軽量 JWT 発行所（Keycloak を置き換え。`keycloak-setup.sh` は削除）。
- `cmd/pdp/extauthz.go`（新規）… Envoy ext_authz → OpenFGA Check のアダプタ口 `/ext_authz`。
  `/access/v1`（AuthZEN）は一覧検索用にそのまま残す。
- `cmd/mcp` … JWT 検証（`internal/jwtverify`・`auth.go`）と点チェック（`guard.Check`）を撤去。
  `x-mcp-user` ヘッダーを信頼。guard は一覧の Search 専用に。
- MCP はポート非公開（入口は Envoy だけ）。
