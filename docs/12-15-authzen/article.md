---
title: AuthZEN Authorization API を MCP サーバーで試してみる
tags: MCP OAuth AuthZEN Authorization Security
---

## 今日の問い

MCP サーバーには、`read_note` や `write_note` のようなツールが並びます。ここで出てくるのが、**誰がどのツールを使っていいか**です。これを **capability**（どの操作を許すか）と呼びます。
ユーザーごとに使わせるツールを限定したいユースケースはあるでしょう。

素朴にやると、各ツールの頭に `if` を置きます。「`writer` ロールでなければ 403」。でもこれはツールが増えるたびにコピーされ、認可の判断がアプリのあちこちに散らばっていきます。

[Day 14](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) の最後に、検証も交換も、必須なのに毎回アプリに書くのはだるいと感想を書いたんですが、今日はその認可判断版です。

**「この操作、していい？」の判断だけを、アプリの外に出せないか。**

## TL;DR

- 各ツールに散らばる capability の `if`（「この操作していい？」）を外に出すのが、**PDP（判断）と PEP（強制）の分離**。
- PEP と PDP のやりとりを標準化したのが **AuthZEN Authorization API 1.0**。
- MCP などのアプリケーションや role が増えるほど、PEP と PDP を分けたのが効いてくる。

## 認可の判断は、今どこにあるか

仕様：[OpenID AuthZEN「Authorization API 1.0」](https://openid.net/specs/authorization-api-1_0.html)（PDP / PEP の区別はこの仕様の Model に基づきます）

### 素朴にやると：capability の if が各ツールに散らばる

MCP の各ツールの頭には、だいたいこういう `if` が並びます。

```go
// read_note
if !hasRole(token, "reader", "writer", "admin") { return forbidden }
// write_note
if !hasRole(token, "writer", "admin")           { return forbidden }
// delete_note
if !hasRole(token, "admin")                     { return forbidden }
```

同じ形が、ツールの数だけコピーされていく。しかも「`admin` は消せる（`delete_note`）」のように**できる操作が増える**たびに、**その分だけツールに `if` を書き足す**ことになります。認可の判断が、アプリのコードに溶けて散らばってしまうでしょう。

<p align="center"><img src="images/decision-app.drawio.svg" alt="素朴に書いた場合の図。左のユーザーが MCP サーバーを呼ぶ。read_note・write_note にはそれぞれ赤枠の『認可（アプリの if）』が付き、read_note は reader/writer/admin のロールが無ければ 403、write_note は writer/admin のロールが無ければ 403 を返す。同じ capability チェックの if がツールごとにコピーされて散らばっている。" width="633"></p>
<p align="center"><b><i>図1：素朴にやると。capability の判断（この操作、していい？）が、各ツールに role 判定の if として散らばっている</i></b></p>

### 判断する場所と、強制する場所を分ける

散らばるのを止めるために、**判断する場所と、強制する場所を分ける**という考え方があります。

- PDP（Policy Decision Point）：ポリシーを見て「できる／できない」を決める係。
- PEP（Policy Enforcement Point）：PDP に聞いて、結果に従って通す／弾く係。アプリ側。

PDP という、ポリシーに沿って deny / allow を返すサーバーを別に立てて、アプリケーション (PEP) が PDP に認可判断を問い合わせるイメージです。

散らばっていた `if` を、PDP のポリシー1箇所にまとめる。MCP は「このユーザー、`can_write` できる？」と聞いて `decision` に従うだけの PEP に徹します。「`admin` は消せる」が増えても、直すのは PDP のポリシーだけで、アプリケーションは無改修でよい。


<p align="center"><img src="images/decision-pdp.drawio.svg" alt="PEP と PDP を分ける図。左のユーザーが MCP サーバーを呼ぶ。read_note・write_note は MCP 内の PEP（聞いて従う）に集まり、PEP が外の PDP へ subject / action / resource を送って decision: true / false を受け取る。PDP の左上には policy の紙（action→必要ロール：can_read←reader/writer/admin、can_write←writer/admin、can_delete←admin）が添えてある。判断は PDP の1箇所に集約されている。" width="650"></p>
<p align="center"><b><i>図2：判断（PDP）と強制（PEP）を分ける。散らばった if を PDP の1ポリシー（action → 必要権限）に集約し、MCP は聞いて従うだけになる</i></b></p>

そして、この PEP と PDP の間の問い合わせを標準化したのが、次に見る **AuthZEN の Authorization API** です。

## AuthZEN Authorization API とは

仕様：[OpenID AuthZEN「Authorization API 1.0」](https://openid.net/specs/authorization-api-1_0.html)

PDP/PEP を分けるという考え自体は古く、[XACML](https://docs.oasis-open.org/xacml/3.0/xacml-3.0-core-spec-os-en.html)（OASIS が定めた、XML でポリシーと問い合わせを書く標準）もありました。

それを、今どきの JSON over HTTP でやり直したのが **AuthZEN の Authorization API** です。

OpenID Foundation の AuthZEN WG が進めていて、**1.0 が今年（2026年）1月に Final Specification になりました**。

AuthZEN で取り決められている、PEP → PDP で認可判定を問い合わせる evaluation API の例を示します。

```http
POST /access/v1/evaluation HTTP/1.1
Host: pdp.example.com
Content-Type: application/json
Authorization: Bearer <token>
```
```json
{
  "subject":  { "type": "user",    "id": "alice@example.com" },
  "action":   { "name": "can_read", "properties": { "method": "GET" } },
  "resource": { "type": "account", "id": "123" },
  "context":  { "time": "1985-10-26T01:22-07:00" }
}
```

PEP は `subject`（誰が）・`action`（何を）・`resource`（何に）・`context`（どんな状況で）の4つ組で、「できる？」を PDP に聞きます。

PDP から返ってくるのは、これだけです。

```json
{ "decision": true }
```

`true` なら通す、`false` なら弾く。理由を付けたいときは、自由形式の `context` に載せられます（標準の `reasons` フィールドはなく、実装任せ）。たとえば拒否のとき。

```json
{
  "decision": false,
  "context": {
    "reason_user":  { "403": "Insufficient privileges. Contact your administrator" },
    "reason_admin": { "403": "Request failed policy C076E82F" }
  }
}
```

PDP を見つける口も決まっていて、`/.well-known/authzen-configuration` にメタデータを置けます。

必須は `policy_decision_point` と `access_evaluation_endpoint` の2つだけ、あとは任意。公開自体も必須ではなく推奨。

上の `/access/v1/evaluation` は既定のパスで、メタデータにエンドポイントがあればそちらが優先。[Day 3](https://qiita.com/kou1046/items/dcdedf12db7a88f255a7) の protected-resource-metadata と同じ、well-known でメタデータを配る流儀ですね。

なお、evaluation はあくまで「この操作、できる？」の点チェックです。「このメモが見れる人は誰か」「このユーザーが読めるメモはどれか」のような **resource レベルの列挙**は、別の仕組み（検索系の口）の話になりますが、今日はそこには踏み込みません。

AuthZEN の細かい解説は他の記事に任せます。

## 作ってみる

### 作るもの

[Day 7](https://qiita.com/kou1046/items/15c81d7decf9dddd874e) の MCP サーバーを土台に、ツールの頭に AuthZEN の問い合わせを足します。capability の判断を PDP に外注するようにします。

- MCP サーバー（PEP）：各ツールの使用時に、PDP に `{subject（role）, action: can_write, resource: note}` を聞いて PDP の応答 `decision` で認可判断。
- PDP（最小の自作 Go）：`/access/v1/evaluation` を実装するだけの小さなサーバー。ポリシーは yaml 形式で宣言的に管理します。
- 認可サーバー Keycloak：`reader`／`writer`／`admin` のユーザーを置き、それぞれ同名の role をトークンに載せる（realm role）。MCP が `subject` の role として PDP へ渡す。
- Postgres：メモの保管。「自分のメモだけ見える」の持ち主絞り（owner）は [Day 7](https://qiita.com/kou1046/items/15c81d7decf9dddd874e) の SQL のまま。


<p align="center"><img src="images/sequence.drawio.svg" alt="read_note / write_note のシーケンス図。ユーザーが ① seed で認可サーバー（Keycloak）にログインして role 付きトークンをもらい、② そのトークンで MCP サーバー（PEP）の write_note を呼ぶ。MCP は、メモを触りに行く前に ③ PDP に『can_write していい？』（subject の role と action）を聞き、decision: true をもらってから、④ 許可されたら Postgres のメモを読む／書き、⑤ 結果を返す（false なら弾く）。PDP の上には policy.yaml（can_read←reader/writer/admin など）が点線『見て判断』で添えてあり、PDP はそれを見て decision を決める。吹き出しで MCP が『メモを触りに行く前に、PDP に聞くで』と言っている。" width="840"></p>
<p align="center"><b><i>図3：read_note / write_note の流れ。MCP（PEP）は、メモを触りに行く前にまず PDP に聞き（③）、許可されてからメモを読む／書く（④）。これが check-first</i></b></p>

### 実際に作ったもの

- https://github.com/kou1046/advent2026-mcp-authz/tree/main/days/12-15-authzen

前提

- Docker、make、jq、openssl、Go

すべて手元（`127.0.0.1`）だけで完結します。

```sh
make up        # Keycloak・MCP(PEP)・PDP・Postgres を立ち上げる（reader / writer / admin を用意）
make exp       # 3人が read / write / delete を試す（PDP の許可／拒否を見る）
make grow      # ポリシーに can_delete ← admin を足す（admin だけ消せるようにする）
make exp       # もう一度。admin の delete だけ通るようになる（MCP 無改修）
make logs      # MCP → PDP の評価（subject / action と decision）を見る
make down      # 片づけ
```

### 実験1：まず素朴に、3人で叩いてみる

`make up` で、`reader`／`writer`／`admin`（それぞれ同名のロールを持つ3人）を用意します。

このとき PDP が読んでいる初期ポリシー（`policy.base.yaml`）はこれです。

```yaml
# cmd/pdp/policy.base.yaml（make up で読み込む）
default: deny

rules:
  can_read:
    roles: [reader, writer, admin]
  can_write:
    roles: [writer, admin]
  # can_delete の rule はまだ無い → delete は default(deny) で全員不可
```

`make exp` で3人がそれぞれ `read_note`／`write_note`／`delete_note` を叩けます。PDP が許可したか拒否したかだけを見ます。

```text
$ make exp
=== reader でログイン ===
  read_note    → ✓ 許可
  write_note   → ✗ 拒否（PDP decision=false）
  delete_note  → ✗ 拒否（PDP decision=false）

=== writer でログイン ===
  read_note    → ✓ 許可
  write_note   → ✓ 許可
  delete_note  → ✗ 拒否（PDP decision=false）

=== admin でログイン ===
  read_note    → ✓ 許可
  write_note   → ✓ 許可
  delete_note  → ✗ 拒否（PDP decision=false）
```

`reader` は読めるけど書けない。正しい。PDP に書いたポリシー通りですね。

ちなみに `delete_note` は、いまは3人とも拒否。PDP に `can_delete` のルールをまだ1つも書いていないので、default で deny です。

`make logs` でログをのぞいてみましょう。たとえば `reader` が `write_note` を叩いたとき、MCP（PEP）は自分で判断せず、PDP にこう聞いていました。

```text
# MCP（PEP）→ PDP に投げた request（AuthZEN。見やすく整形）
POST http://pdp:9200/access/v1/evaluation
{
  "subject": {
    "type": "user",
    "id": "e5eb94f6-8f9c-485f-9cc0-934686a4cb92",
    "properties": {
      "roles": ["default-roles-mcp", "reader", "offline_access", "uma_authorization"]
    }
  },
  "action":   { "name": "can_write" },
  "resource": { "type": "note", "id": "" }
}

# PDP → MCP（PEP）の response
{ "decision": false }
```

`subject.properties` に載せるのは `roles` だけ。今日の判断材料がそれと `action` しか無いからです。

`resource` は型（`note`）どまりで、`id` は空文字 `""` にしています。AuthZEN では `resource.id` が必須なので外せませんが、「特定のノートに書き込む権限があるか」を確認するわけではないので、中身は空のまま送っています。

なお仕様の例では PEP→PDP の呼び出しに `Authorization: Bearer` が付きますが、このラボは手元の閉じた network なので、PEP は認証なしで PDP を呼んでいます（本番で PDP を別サービスに出すなら、ここも守る必要があります）。

同じやり取りを PDP 側から見るとこうです。

```text
# PDP のログ：何を聞かれて、何を返したか（subject の role と action → decision）
eval subject=e5eb94f6-8f9c-485f-9cc0-934686a4cb92 action=can_write roles=[default-roles-mcp reader offline_access uma_authorization] -> decision=false
```

MCP は `can_write` を自分で判断していません。`reader` のロールと `can_write` を丸ごと PDP に渡して、`{"decision": false}` をもらって弾いただけ。

「聞いて従う」が、request と response にそのまま出ています。ちなみに `roles` には Keycloak の既定ロール（`default-roles-mcp` など）も混ざりますが、policy が見るのは `reader` / `writer` / `admin` だけです。

### 実験2：ルールを1つ増やして、もう一度叩く（MCP は無改修）

要件を1つ足します。**「`admin` ロールは、メモを消せる（`delete_note`）」**。

各ツールに `if role == "admin"` を書き足して回るのではなく、PDP のポリシー（素の YAML）に rule を1つ足すだけ。実験1の `policy.base.yaml` との差分はこれだけです。

```diff
 # cmd/pdp/policy.yaml
 default: deny
 rules:
   can_read:
     roles: [reader, writer, admin]
   can_write:
     roles: [writer, admin]
+  can_delete:
+    roles: [admin]
```

あとは PDP だけ作り直して（`make grow`）、さっきと**同じ `make exp` をもう一度**叩くだけ。コード（MCP も PDP も）は1行も触りません。

```text
$ make grow    # can_delete ← admin をポリシーに足す（PDP だけ再起動）
$ make exp     # さっきと同じコマンド。変わるのは admin の delete だけ
...
=== admin でログイン ===
  read_note    → ✓ 許可
  write_note   → ✓ 許可
  delete_note  → ✓ 許可      ← さっきは拒否だった。admin だけ消せるようになった
```

`reader` と `writer` の行は1文字も変わりません（省略）。動いたのは admin の `delete_note` だけ。`delete_note` ツール自体は実験1のときからありましたが、`can_delete` のルールが無くて誰も通れなかった。それを rule 1つ足して開けただけです。

ログを見ると、`admin` が `delete_note` を叩いたときの PEP→PDP の request は、実験1のときと**1バイトも変わっていません**。変わったのは PDP が返す decision だけ。

```text
# 実験1：admin の can_delete は false（can_delete のルールがまだ無い）
eval subject=cf7cbf17-… action=can_delete roles=[… admin …] -> decision=false

# 実験2：同じ subject・同じ action・同じ request。PDP のポリシーに rule を1つ足しただけで true に
eval subject=cf7cbf17-… action=can_delete roles=[… admin …] -> decision=true
```

聞く側（PEP）は何も知らないまま。判断が1箇所（PDP のポリシー）に集まっていると、こう効いてきます。

認可のルールが育つほど、「判断を1箇所で変えられる」のありがたみが出てきます。

## 感想

**今回は MCP が1つなので、別サーバー（PDP）に切り出すありがたみは薄い**です。往復が増えるぶん、むしろ重いくらい。効いてくるのは、MCP が増えたり権限ロジックが込み入って、「どのロールが何をできるか」を宣言的に一覧で見たくなったときでしょう。

そもそも **AuthZEN が標準化したのは PEP と PDP の“聞き方”だけ**で、どこに何を置くか（境界）までは決めてくれません。なので今回は、自分なりに切り分けました。

そこで引っかかったのが、**PDP にポリシーとなる YAML を置いた**ことです。

今回の YAML には、「`writer` の role には `can_write` を許可する」のようなポリシーを書きました。ツール名（`write_note`）こそ MCP 側の対応表に残しましたが、`can_write` という action も `writer` という role も、結局このアプリの語彙です。

PDP がアプリと切り離されたはずなのに、PDP がアプリの知識を持っているのです。

どこまでを PDP に持たせ、どこからをアプリが握るのか、の線引きが自分の中でまだ固まっていません。この手の知識は PEP 側に持って、判断に要るぶんだけ PDP に渡す、という分け方もあるはずです。

結局、PEP / PDP の分け方は状況次第で、アプリの特性に合わせて「ここは外、ここはアプリ」を自分で選択できるようになりたいですね。

## 次回

今回やったのは、おおまかに言えば「この role を持つ人は、どの note でも読める／書ける／消せる」という粒度の判定でした。capability（操作）レベルどまりで、**リソースレベル**の認可までは踏み込んでいません。

次回は「このノートだけ読める／書ける／消せる」のような、**リソース単位の保護**を PDP で実装してみます。具体的には **ReBAC**（OpenFGA）で、「誰がどのノートの owner / viewer か」という関係を使って判断する方向です。
