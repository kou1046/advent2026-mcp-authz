---
title: 認可を毎回アプリに書くの、もう疲れた。Envoy に剥がす（仮）
tags: MCP Envoy 認可 PEP sidecar
---

## 今日の問い

認可は、どのリクエストにも必ず要る横断的な関心です。でも毎回アプリのコードに書くのは面倒だし、プロダクトごとに独自の認可処理が散らばっていきます。

そこでこれまで、認可の**判定**（許すか／弾くか）はアプリの外の PDP に出し、ルールは ReBAC / ABAC で書いてきました（[Day 15](https://qiita.com/kou1046/items/057f506ac2f959e09589) から [Day 17](https://qiita.com/kou1046/items/76ac7b36dafd9ff77efe)）。

ただ、トークンの**検証**と「PDP に聞いてから通す」**PEP** は、まだアプリの中に残っています。判定は外に出せたけど、検証と強制はアプリの仕事のまま。

これも、もう一段アプリの手前に出せないでしょうか。PEP を proxy や gateway に置けば、アプリは「通ってきたリクエストは認可済み」と信じて、本来の仕事だけに集中できるはずです。

**認可の検証と強制は、どこまでアプリの手前に出せて、何が残るのでしょうか。**

## TL;DR

- 認可を強制する場所（PEP）は、アプリの中とは限らない。手前の proxy に出せる。今回は Envoy で、トークンの検証（jwt_authn）と PEP（ext_authz）を剥がした。
- リクエストの body を PDP に渡せば、「このメモを読んでいいか」まで Envoy の手前で弾ける。アプリは JWT を見なくなった。
- 残ったのは、一覧の絞り込みと、関係（タプル）の書き込み。401 の道案内のように、アプリが細かく作り込んでいた応答は、そのままでは外に出せない。

## 認可はどこで強制するか

参考：[OWASP Authorization Patterns Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Patterns_Cheat_Sheet.html)

OWASP の Authorization Patterns Cheat Sheet は、それを「**どこで強制するか**」、つまり PEP（通す／弾くを実行する場所）とポリシー（判定のルール）をどこに置くか、で整理しています。

ここでは、その整理をアプリから外へ出ていく順に3つ並べてみます。下にいくほど、認可がアプリの外へ出ていきます。

### アプリの中で全部やる（Policies in Application Code）

<p align="center"><img src="images/stage1.drawio.svg" alt="リクエスト→アプリ（MCP）。アプリの箱の中に、ビジネス・検証・PEP のカードと、点線枠『PDP（埋め込み）』の中に判定・ポリシーのカード。検証も判定も強制も、すべてアプリの中にある。アプリの箱は紙束状に重ねて複数のアプリを表す。" width="307"></p>
<p align="center"><b><i>図1：全部アプリの中。検証・判定（PDP）・強制（PEP）がビジネスコードと同居（紙束＝アプリは複数）</i></b></p>

いちばん素朴な形です。トークンの検証も、「この人は編集していいか」の判定も、通す／弾くの強制も、ぜんぶビジネスコードの中でやる。

ハンドラの先頭で `if !canEdit(user, note) { return 403 }` と書くイメージ。判定のエンジン（PDP）も、図のとおりアプリに埋め込まれたまま同居しています。

小規模なアプリであればこれで十分でしょう。

でもアプリケーションが大きくなると、認可のチェックがハンドラごとに散らばって、どこかで書き忘れても気づけない。
ルールを1つ変えるたびにアプリをビルドし直してデプロイ。同じ認可ルールを別のサービスでも使いたくても、コピーするしかない。

### ポリシーだけ外に出す（Separately Managed Policies）

<p align="center"><img src="images/stage2.drawio.svg" alt="リクエスト→アプリ（MCP、ビジネス・検証・PEP のカード）→『聞く』→PDP（外、判定・ポリシーのカード）。判定だけをアプリの外の PDP に出し、アプリは検証と PEP を持ったまま PDP に聞く。アプリは紙束状で複数、PDP は1つ。" width="507"></p>
<p align="center"><b><i>図2：判定だけ外の PDP に。検証・PEP はアプリに残る。複数アプリで PDP を共有（いまここ）</i></b></p>

次に、判定（PDP）だけをアプリの外に出します。

アプリは検証と PEP を持ったまま、「許すかどうか」の判断は外の PDP に預ける。[Day 15](https://qiita.com/kou1046/items/057f506ac2f959e09589) から [Day 17](https://qiita.com/kou1046/items/76ac7b36dafd9ff77efe) で作ってきたのがこれです。

認可のポリシーがビジネスコードと別管理になります。

ポリシーを単独でレビューでき、複数サービスで同じ PDP を共有できる。アプリのコードには `pdp.Check(...)` を呼んで、false なら 403 を返す処理が残るだけ。

ただ、トークンの検証と「PDP に聞いてから通す」PEP の配線は、まだ各アプリのコードに残っています。認可のうち判定は外に出せたけど、強制はアプリの仕事のまま。

### PEP ごと手前に出す（Gateway and Proxy Enforcement）

<p align="center"><img src="images/stage3.drawio.svg" alt="リクエスト→proxy（手前、検証・PEP のカード）→『context を渡す』→アプリ（MCP、ビジネスのカードだけ）。proxy→『聞く』→PDP（外、判定・ポリシーのカード）。検証と PEP ごと proxy に出し、アプリはビジネスだけになる。proxy とアプリは紙束状で複数（各アプリに proxy が付く）、PDP は1つ。" width="579"></p>
<p align="center"><b><i>図3：検証・PEP ごと proxy へ。通った分だけ context を付けてアプリに渡す（今日）</i></b></p>

最後に、検証と PEP **ごと**アプリの手前に出します。

リクエストはまず proxy に入り、proxy がトークンを検証し、PDP に聞き、通ったものだけをアプリに流す。

アプリには「誰からの、認可済みのリクエストか」を context として渡します。

ねらいは、アプリから認可コードが消えて、「手元に来たリクエストはもう認可済み」と信じて本来のロジックに集中できる状態です。

ただし OWASP は、ゲートウェイの強制は粗いルールで、proxy に文脈が足りないときはオブジェクト単位の細かいチェックをサービス側に残す、とも書いています。

この proxy は、アプリの前段に1つ置く（reverse proxy / API gateway）か、各アプリの隣に1つずつ付ける（sidecar）か、それらを束ねる（service mesh）か、で形が変わります。今回は **sidecar** の形を試してみます。

## 何を使って剥がすか

認可を proxy に剥がすのに、最低限ほしいパーツは2つです。

- JWT の検証：トークンの署名・`aud`・`iss`・`exp` を proxy 側で確かめる。
- リクエストを外に出して判定を仰ぐ機能：proxy が受けたリクエストを外部サービス（PDP）に渡し、その応答（allow / deny）で通す・弾くを決める。

<p align="center"><img src="images/peel-front.drawio.svg" alt="ユーザー→前段（アプリの手前に置くもの）→アプリ（本処理だけ）。前段の中で ① JWT を検証 → ② subrequest で判定を仰ぐ、と進み、subrequest は外の『判定（外のサービス）』に allow/deny を聞く。通れば前段からアプリへ渡す。" width="553"></p>
<p align="center"><b><i>図4：前段で JWT を検証 → subrequest で判定を仰ぎ、通った分だけアプリへ。アプリは本処理だけ</i></b></p>

候補はいくつもあります。

| 候補 | JWT の検証 | リクエスト外出し（判定委譲） |
|---|---|---|
| **Envoy**（proxy / sidecar） | [jwt_authn](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/jwt_authn_filter) | [ext_authz](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/ext_authz_filter)（`with_request_body` で body も） |
| AWS API Gateway | [JWT authorizer](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-jwt-authorizer.html)（HTTP API） | [Lambda authorizer](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-lambda-authorizer.html)（ただし body は渡らない） |
| NGINX | [auth_jwt](https://nginx.org/en/docs/http/ngx_http_auth_jwt_module.html)（Plus）／ njs・Lua（OSS） | [auth_request](https://nginx.org/en/docs/http/ngx_http_auth_request_module.html)（サブリクエスト） |
| Kong | [jwt プラグイン](https://docs.konghq.com/hub/kong-inc/jwt/) | [OPA プラグイン](https://docs.konghq.com/hub/kong-inc/opa/)（Enterprise） |

今回は **Envoy** を使ってみます。決め手は2つ。

1. 2つともネイティブ（jwt_authn / ext_authz）で、設定ファイルだけで組める。
2. `with_request_body` で、クライアントのリクエストに乗った body を PDP まで渡せる。JSON-RPC のツール単位の認可まで射程に入る。

AWS API Gateway ＋ Lambda authorizer も、「検証＋粗い allow / deny」までは同じ形でできます。ただ Lambda authorizer は body を受け取らないので、ツール単位の認可になると苦しい。ローカルで完結して試せる点でも、今回は Envoy が楽です。

## Envoy の中で認可はどう分かれるか

仕様：[Envoy HTTP filters（アーキ概要）](https://www.envoyproxy.io/docs/envoy/latest/intro/arch_overview/http/http_filters)

図3では proxy の中に「検証」と「PEP」のカードを置きました。これを Envoy で組むと、**HTTP フィルターの並び**になります。リクエストは上から順にフィルターを通り、途中で弾かれなければアプリに届く。認可に関わるのは次の3つです。

<p align="center"><img src="images/envoy-filters.drawio.svg" alt="Envoy（sidecar、Envoy ロゴ付き）の中を縦に通るフィルターチェーン。リクエスト→jwt_authn（検証）→ext_authz（PEP）→（点線で選択肢の）ext_proc→context を渡す→アプリ（MCP、ビジネス）。ext_authz から横に PDP（外）へ『必要な情報を載せて聞く』。注釈：jwt_authn は署名・aud・iss・exp を検証、ext_proc は body を書き換える場合の口で今回は使わない。" width="472"></p>
<p align="center"><b><i>図5：Envoy の中。jwt_authn＝検証、ext_authz＝PEP（PDP に聞く・body も渡せる）、ext_proc は今回不使用（点線）</i></b></p>

- jwt_authn：トークンの検証。Authorization の JWT を署名・`aud`・`iss`・`exp` まで確かめ、通らなければアプリに届く前に落とす。自前の JWKS 検証がここに移る。
- ext_authz：PEP。通していいかを外の PDP に委譲。`with_request_body` で body も渡せば、どのツールを呼ぶか（`params.name`）まで判定材料にできる。
- ext_proc：ツール名をヘッダーに起こす等の前処理用。今回は使わない。

## 作るもの

[Day 17](https://qiita.com/kou1046/items/76ac7b36dafd9ff77efe) のラボ（MCP ＋ 自作 PDP ＋ OpenFGA）に、**軽量 issuer** と **Envoy** を足します。

動くサービスは6つ：issuer（JWT 発行）／Envoy（検証と PEP）／PDP（判定）／MCP（本処理）／OpenFGA／Postgres。

<p align="center"><img src="images/lab-arch.drawio.svg" alt="6サービスの構成図（Go 製サービスに Go ロゴ、Envoy と OpenFGA にロゴ、Envoy は赤枠で『認可ゲート』）。クライアント→Envoy（sidecar、中に jwt_authn（検証）と ext_authz（PEP）のカード）→MCP（アプリ、x-mcp-user を信じる）→Postgres（notes）。jwt_authn は簡易 issuer（JWKS / token 発行）に検証。2つの経路を色分け：ext_authz→PDP→OpenFGA は青＝Check（点の判定、Envoy に剥がせた）、MCP→PDP→OpenFGA は緑＝Search／ListObjects（一覧の絞り込み、アプリに残った）。" width="699"></p>
<p align="center"><b><i>図6：6サービスの構成。青＝Check（点の判定、Envoy に剥がせた）／緑＝Search（一覧の絞り込み、アプリに残った）</i></b></p>

### 検証を Envoy へ（jwt_authn）

`envoy.yaml` の1段目。JWKS を issuer から取り、署名・`aud`・`iss`・`exp` を Envoy が確かめます。

```yaml
- name: envoy.filters.http.jwt_authn
  typed_config:
    "@type": .../jwt_authn.v3.JwtAuthentication
    providers:
      local:
        issuer: "http://issuer:9000"
        audiences: ["mcp-server"]
        forward: true   # 検証後もトークンを上流へ素通し（今回アプリは x-mcp-user しか見ないので任意）
        remote_jwks:
          http_uri: { uri: "http://issuer:9000/.well-known/jwks.json", cluster: issuer, timeout: 5s }
          cache_duration: { seconds: 300 }
        claim_to_headers:
        - { header_name: "x-mcp-user", claim_name: "sub" }   # 検証した sub を x-mcp-user に起こす
    rules:
    - match: { prefix: "/" }
      requires: { provider_name: "local" }
```

肝は `claim_to_headers`。検証したトークンの `sub` を `x-mcp-user` に起こして下流に渡します。

アプリケーションはこの値を見て誰がきたかを判断します。Envoy はこのヘッダーを claim の値で上書きするので、クライアントが同じヘッダーを付けてきても効きません。

### PEP を Envoy へ（ext_authz）

2段目。通すかどうかを、body を載せて PDP にリクエストを投げます。

```yaml
- name: envoy.filters.http.ext_authz
  typed_config:
    "@type": .../ext_authz.v3.ExtAuthz
    http_service:
      server_uri: { uri: "http://pdp:9200", cluster: pdp, timeout: 2s }
      path_prefix: "/ext_authz"
    allowed_headers:    # filter 直下（ExtAuthz.allowed_headers）。PDP に渡すヘッダー
      patterns: [{ exact: "x-mcp-user" }, { exact: "content-type" }, { prefix: "mcp-" }]
    with_request_body: { max_request_bytes: 65536, allow_partial_message: false }
    failure_mode_allow: false   # PDP が落ちたら通さない（fail-closed）
```

`with_request_body` で body も PDP に渡る。PDP 側は、Envoy の問い合わせを受けて OpenFGA の Check に変換するアダプタ（`/ext_authz`）です。

```go
user := r.Header.Get("X-Mcp-User")        // jwt_authn が起こした「誰か」。無ければ deny
if user == "" { deny(w, "no identity"); return }

var peek jsonrpcPeek
json.Unmarshal(body, &peek)                // body の JSON-RPC を覗く
if peek.Method != "tools/call" { allow(...); return }  // initialize 等はツール実行でないので通す
action := toolAction[peek.Params.Name]     // read_note→can_read, write_note→can_write ...
// 作成・一覧（id 無し）は粗く通し、それ以外は object 単位で Check
ok, _ := s.fga.Check(ctx, "user:"+user, relationFor[action], "note:"+id, time.Now())
if ok { allow(...) } else { deny(w, "forbidden") }   // 200 か 403
```

ここで1つ重要な点。

てっきり Day 15 の PDP にそのまま繋がると思っていたのですが、Envoy の ext_authz が話すのは AuthZEN ではありません。

そこで間に、ext_authz の呼び出しを判定につなぐ変換アダプタを1枚挟んでいます。

既存の AuthZEN エンドポイント（`/access/v1`）はそのまま残します。

### 発行は軽量 issuer で

本物の IdP は重いので、RS256 の鍵を起動時に1つ作り、JWKS（`/.well-known/jwks.json`）と `GET /token?sub=<名前>` だけを配る小さな Go サービスにしました。Keycloak の代わり。

### アプリに残るもの

MCP からは JWT 検証も点チェック（通す/弾く）も消え、`x-mcp-user` を信じるだけになりました。ただし全部は消えていません。

読めるメモの一覧を返す処理は、アプリに残っています。

```go
// id なし＝一覧。読める note の id を Search で絞ってから、その本体だけ返す。
ids, _ := s.guard.Search(ctx, authz.ToolReadNote, "note")
```

もうひとつ、OpenFGA の関係（タプル）を書く側もアプリのまま残っています。

メモ作成時の owner という関係、共有時の viewer という関係、削除時のタプルの後片づけで、MCP が OpenFGA を直接叩きます。「期限つきは viewer だけ」のような共有のルールもアプリ側です。

OWASP が言っていた「proxy に文脈が足りないとオブジェクト単位のチェックはサービスに残る」は、今回 body を渡したおかげで、メモ1件ごとの判定までは手前に出せました。残ったのは、その先の一覧の絞り込みです。

### 実際に作ったもの

- https://github.com/kou1046/advent2026-mcp-authz/tree/main/days/12-18-peel-authz-to-envoy

## 試してみる

`make up` で6サービスを立ち上げ、`make exp` で issuer からトークンをもらって Envoy（`:10000`）越しに叩きます。

**どこで落ちたか**を観察します。200 なら通過。401 なら Envoy jwt_authn。403 なら Envoy ext_authz→PDP で弾かれる。

```
=== ① alice：メモを作る（owner になる） ===
  write_note（作成）             → 200 ✓ 通過  # note=n2
=== ② alice：自分のメモを読む → 通る ===
  read_note n2               → 200 ✓ 通過  # owner なので ✓
=== ③ トークン無し → Envoy jwt_authn が弾く ===
  read_note n2               → 401 ✗ Envoy jwt_authn（検証）で拒否
=== ④ 偽トークン → Envoy jwt_authn が弾く ===
  read_note n2               → 401 ✗ Envoy jwt_authn（検証）で拒否
=== ⑤ bob：alice のメモを読む → Envoy ext_authz→PDP が弾く ===
  read_note n2               → 403 ✗ Envoy ext_authz→PDP（判定）で拒否
=== ⑥ bob：alice のメモを書き換える → 403 ===
  write_note n2              → 403 ✗ Envoy ext_authz→PDP（判定）で拒否
=== ⑦ bob：一覧（共有前）→ 読める id は無い ===
  read_note（一覧・bob）          → 200 ✓ 通過  # 見れる=[]
=== ⑧ alice：bob に viewer 共有 → bob が読め、一覧にも出る ===
  share_note n2 to=bob       → 200 ✓ 通過  # viewer タプルを書く
  read_note n2（bob）          → 200 ✓ 通過  # さっきは 403、今度は 200
  read_note（一覧・bob）          → 200 ✓ 通過  # 見れる=[n2]（共有前は空）
=== ⑨ alice：一覧 → 読める id だけ返る ===
  read_note（一覧・alice）        → 200 ✓ 通過  # 見れる=[n2]
=== ⑩ bob が x-mcp-user: alice を偽装 → それでも bob 扱い（403） ===
  share_note n2（偽装 alice）    → 403 ✗ Envoy ext_authz→PDP（判定）で拒否  # Envoy が claim(bob) で上書き
=== ⑪ Envoy を通さず MCP を直接叩く → 届かない ===
  POST mcp:8080（Envoy 迂回）    → 届かない（dial tcp 127.0.0.1:8080: connect: connection refused）
```

③④ を見ると、最初の `initialize` の時点で 401 が返っています。**アプリは JWT の存在すら知らない**のに、ちゃんと落ちる。

検証コードは手前の Envoy に移って、リクエストはアプリまで届いてすらいません。

⑤ が今回の肝。bob は alice のメモと関係が無い（viewer でない）。

でもツール名（`read_note`）も対象 id も、JSON-RPC の body の中にいます。ヘッダーだけ見てたら分からない。PDP 側のログを見ると：

```
ext_authz user=user:alice tool=read_note  action=can_read(viewer)  object=note:n2 -> ALLOW
ext_authz user=user:bob   tool=read_note  action=can_read(viewer)  object=note:n2 -> DENY
ext_authz user=user:bob   tool=write_note action=can_write(editor) object=note:n2 -> DENY
ext_authz user=user:alice tool=share_note action=can_share(owner)  object=note:n2 -> ALLOW
ext_authz user=user:bob   tool=read_note  action=can_read(viewer)  object=note:n2 -> ALLOW
ext_authz user=user:bob   tool=share_note action=can_share(owner)  object=note:n2 -> DENY
```

`with_request_body` で body まで渡したから、PDP は「bob が `note:n2` を read できるか」まで判定できてる。

⑦⑧ は AuthZEN の Resource Search の結果。閲覧できるノートの絞り込みが効いているのが見えます。

共有前、bob の一覧は `[]`（読めるものが無い）。alice が viewer 共有した瞬間、bob の一覧は `[n2]` に変わり、1件読みも 403→200 に反転する。コードは何も変えてない。alice の一覧（⑨）も同じで、読める id だけが返ります。

⑩ は偽装の検証です。

bob が `x-mcp-user: alice` を自分で付けて share_note を叩いても、通りません。Envoy の jwt_authn がトークンの `sub`（bob）で `x-mcp-user` を**上書き**するので、PDP が見るのは bob。ログにも `user=user:bob ... share_note ... -> DENY` と出ていて、alice には化けられない。

⑪ はそもそも迂回できるか。MCP のポートは外に出していないので、Envoy を通さず MCP を直接叩くと `connection refused`。

検証も、通す・弾くの判定も、Envoy の手前で済むようになりました。

## 感想

いちばんの体験は、**アプリの外に認可のゲートを1枚立てた**ことです。

アプリから認可ロジックが剥がれると、アプリチームは「手元に来たリクエストはもう認可済み」と信じて、顧客の価値を作る開発に集中できます。どのリクエストにも要る横断的な関心を、アプリの外に出せるのは嬉しいですが、deny された request を条件付きでゴニョゴニョするようなケースは向いてないのかもしれません。

たとえば 401 のレスポンス。これまではアプリが `WWW-Authenticate` に `resource_metadata`（RFC 9728）を載せて、認可サーバーへの道案内をしていました。でも検証を Envoy に剥がすと、401 を返すのは jwt_authn。アプリが作り込んでいたこの道案内は、そのまま外には出せず、アプリの手を離れていました。

また、proxy（Envoy）のイメージを組む段では、結局この認可ゲートと向き合うことになります。手元の開発にも Envoy が要ります。

設定を1つ間違えたり、仕様をわかってないと「なぜか全部 401」になって、デバッグはそこそこ骨が折れそうだなと思いました。まあ、昨今は LLM がいるので、ログ調査で詰むことは減りそうですが。


## 次回

検証と判定（PEP）は Envoy に剥がせました。でも、認可まわりでアプリに残っている仕事はまだあります。[Day 14](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) でやった **token exchange**（下流 API に渡す前に、トークンの aud を渡す相手用に付け替える交換）です。

次回は、これも Envoy に剥がせるか試します。

## 参考文献

- [OWASP Authorization Patterns Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Patterns_Cheat_Sheet.html)
- Envoy：[HTTP filters（アーキ概要）](https://www.envoyproxy.io/docs/envoy/latest/intro/arch_overview/http/http_filters) ／ [jwt_authn](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/jwt_authn_filter) ／ [ext_authz](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/ext_authz_filter)
- [RFC 9728: OAuth 2.0 Protected Resource Metadata](https://www.rfc-editor.org/rfc/rfc9728.html)（401 からの discovery）
- [OpenFGA](https://openfga.dev/)（Check / ListObjects / Conditions）／ [AuthZEN（OpenID）](https://openid.net/wg/authzen/)
- 本シリーズ：[Day 6 トークン検証](https://qiita.com/kou1046/items/a9ac5eca52b1d9671959) ／ [Day 14 token exchange](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) ／ [Day 15 AuthZEN・自作 PDP](https://qiita.com/kou1046/items/057f506ac2f959e09589) ／ [Day 16 ReBAC・OpenFGA](https://qiita.com/kou1046/items/bd2470b2fe8ff5c2443f) ／ [Day 17 RBAC/ReBAC/ABAC](https://qiita.com/kou1046/items/76ac7b36dafd9ff77efe)
