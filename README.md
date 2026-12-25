# MCP × OAuth × AuthZEN — 自作MCPでイマドキの認可を一通り試してみる

MCP サーバーの認可を、SDK やマネージドのサービスに頼らず1つずつ自作しながら学んだ、25日ぶんの記録です。OAuth での入口の認可（認可サーバーの発見・クライアント登録・トークンの検証と交換）から、その先のアクセス制御（RBAC / ReBAC / ABAC、AuthZEN、OpenFGA）、そして全部をまとめた MCP gateway を AWS に立てるところまでを扱います。

各回の解説は Qiita、動かせるコードと図はこのリポジトリにあります（記事は `docs/`、ラボのコードは `days/`）。

Qiita アドベントカレンダー：[MCP × OAuth × AuthZEN（2026）](https://qiita.com/advent-calendar/2026/mcp-authz)

## 記事一覧

| Day | テーマ | 記事 | このリポジトリ |
| ---:| --- | --- | --- |
| 1 | claude.ai が MCP の URL からログインに辿り着くまでを、仕様から追う | [Qiita](https://qiita.com/kou1046/items/8a45872acc41e9d14919) | [docs](docs/12-01-mcp-registration) |
| 2 | 最新仕様どおりだと繋がらない。本命は古い版の `initialize` | [Qiita](https://qiita.com/kou1046/items/e21d28ebeadb1e0a4292) | [docs](docs/12-02-minimal-mcp) |
| 3 | 401 で認可サーバーを探させる。登録方式は claude が選び直す | [Qiita](https://qiita.com/kou1046/items/dcdedf12db7a88f255a7) | [docs](docs/12-03-protected-resource-metadata) |
| 4 | 認可サーバーを Keycloak に差し替える（コードは1行も変えない） | [Qiita](https://qiita.com/kou1046/items/e53ef45bdb4c8576ce09) | [docs](docs/12-04-authorization-server) |
| 5 | メタデータの `resource` を書き換えて、トークンの宛先を偽る | [Qiita](https://qiita.com/kou1046/items/43a1cb1599580cbd5439) | [docs](docs/12-05-authorization-code-flow) |
| 6 | トークンの検証を入れ、正常なトークンにも 401 を返し続ける | [Qiita](https://qiita.com/kou1046/items/a9ac5eca52b1d9671959) | [docs](docs/12-06-token-validation) |
| 7 | 認可サーバーを2つに増やす | [Qiita](https://qiita.com/kou1046/items/15c81d7decf9dddd874e) | [docs](docs/12-07-owner-check) |
| 8 | マルチテナント：URL で分ける / ログイン画面で選ばせる | [Qiita](https://qiita.com/kou1046/items/edd5128cedd69bf2660c) | [docs](docs/12-08-tenant-separation) |
| 9 | `redirect_uri`・`state`・PKCE を1つずつ外して攻撃する | [Qiita](https://qiita.com/kou1046/items/365edd73a3adb813338e) | [docs](docs/12-09-break-pkce) |
| 10 | 認可の前に、WAF でどこまで守れるか | [Qiita](https://qiita.com/kou1046/items/e510a49470bbe8616261) | [docs](docs/12-10-gatekeeper) |
| 11 | 静的登録。`redirect_uri` をワイルドカードにすると漏れる | [Qiita](https://qiita.com/kou1046/items/10a8d9c818b1e66f02c4) | [docs](docs/12-11-pre-registration) |
| 12 | DCR の窓口を開けっ放しにして、攻撃者になって叩く | [Qiita](https://qiita.com/kou1046/items/79512439bb847d7b16b8) | [docs](docs/12-12-dcr) |
| 13 | CIMD。名乗られた URL を取りに行くと SSRF になる | [Qiita](https://qiita.com/kou1046/items/a6587410edca358b69f8) | [docs](docs/12-13-cimd) |
| 14 | 下流へのトークン素通しと、token exchange で宛先を切り直す | [Qiita](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) | [docs](docs/12-14-token-exchange) |
| 15 | 認可ロジックをアプリの外へ。問い合わせは AuthZEN | [Qiita](https://qiita.com/kou1046/items/057f506ac2f959e09589) | [docs](docs/12-15-authzen) |
| 16 | メモの共有を OpenFGA の ReBAC で作る | [Qiita](https://qiita.com/kou1046/items/bd2470b2fe8ff5c2443f) | [docs](docs/12-16-rebac-openfga) |
| 17 | 期限つき共有。RBAC・ReBAC・ABAC は重ねるもの | [Qiita](https://qiita.com/kou1046/items/76ac7b36dafd9ff77efe) | [docs](docs/12-17-abac) |
| 18 | トークン検証と tool 認可を、手前の Envoy に剥がす | [Qiita](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d) | [docs](docs/12-18-peel-authz-to-envoy) |
| 19 | token exchange も Envoy に剥がす | [Qiita](https://qiita.com/kou1046/items/7465bd5563eb97a136fb) | [docs](docs/12-19-token-exchange-to-envoy) |
| 20 | 剥がした部品を1台に寄せて MCP gateway を自作する | [Qiita](https://qiita.com/kou1046/items/58d18afafb26df01ac4c) | [docs](docs/12-20-build-mcp-gateway) |
| 21 | 自作した部品が AgentCore のどれに当たるかを並べる | [Qiita](https://qiita.com/kou1046/items/f24233b4fd72b2fa1fe8) | [docs](docs/12-21-mcp-gateway-on-aws) |
| 22 | AWS で自前で組むなら、の構成を図に落とす | [Qiita](https://qiita.com/kou1046/items/e2633be34cd3edd99dfe) | [docs](docs/12-22-mcp-gateway-on-ecs) |
| 23 | その構成を実際に AWS に立てて、claude.ai から呼ぶ | [Qiita](https://qiita.com/kou1046/items/105521845734022ca7a5) | [docs](docs/12-23-deploy-mcp-gateway) |
| 24 | 振り返り | [Qiita](https://qiita.com/kou1046/items/26c9ee0dc2a8e4c2af0c) | [docs](docs/12-24-retrospective) |
| 25 | 番外編：claude.ai は URL のパスを分けると呼びに来ない | [Qiita](https://qiita.com/kou1046/items/ffde6d39ea9ab4f54abf) | [docs](docs/12-25-connector-path) |
