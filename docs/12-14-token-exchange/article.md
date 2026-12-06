---
title: それって、あなた宛てのトークンじゃないですよね。token exchange で宛先を切り直す
tags: MCP OAuth Keycloak TokenExchange Security
---

## 今日の問い

MCP サーバーは、ユーザーのトークンを受け取ります。その `aud`（宛先）は MCP サーバーです。[Day 6](https://qiita.com/kou1046/items/a9ac5eca52b1d9671959) では、この `aud` を検証して「自分宛てのトークンか」を確かめ、守る側に立ちました。

今日はその続きです。MCP は受け取ったあと、別の下流 API、たとえば社内 API やストレージを、そのユーザーとして叩きたくなる。いちばん楽なのは、受け取ったトークンを、そのまま下流に横流しすること。これを Token Passthrough と言います。

楽なのに、なぜダメなのか。Day 6 では守る側で見た `aud` を、今日は攻撃者になって、無視するとどこまで越境するかを確かめます。

## TL;DR

- 受け取った `aud`=MCP のトークンを下流にそのまま渡す Token Passthrough は、MCP 仕様が禁止。
- 下流が `aud` を正しく見ていれば、`aud`=MCP のトークンは 401 で弾かれ、横流しは動かない。動かすには関わる全下流で `aud` 検証を殺すしかなく、その時点で1枚のトークンが複数サービスを通る＝横移動（lateral movement）。
- 直し方は token exchange（RFC 8693）。下流を叩く前に、AS で `aud`=下流 の別トークンに切り直す。拾われても通る扉は1枚に絞られ、誰が交換したかは `azp` に残る。

## やりたいこと：MCP が下流 API をユーザーとして叩く

これまで、MCP サーバーの中で read_note / write_note としてメモを返してきました。でも実際の MCP は、自分だけで完結しないことが多い。別の下流 API を、ユーザーの権限で叩きたくなります。社内 API、ストレージ、別のマイクロサービス。

MCP サーバーの手元には、ユーザーのトークンが1枚あります。下流をそのユーザーとして叩くなら、いちばん手っ取り早いのは、そのトークンを、そのまま下流の `Authorization` に付けて送ること。コードも一行で済みます。

これが Token Passthrough です。そして、ここが今日の落とし穴です。

<p align="center"><img src="images/intent.drawio.svg" alt="MCP が下流 API を alice として叩きたい図。上から alice（claude.ai を使う人）→① ログインして使う→ claude.ai（MCP クライアント）→② alice のトークンを渡す（aud=MCP / scope=notes:read / azp=claude.ai）→ MCP サーバー（持っている：alice のトークン）→③ alice として叩きたい（どう渡す？）→ 下流 API A（社内 API）。MCP サーバーの吹き出し『ワイ向けに発行された token なのに、そのまま渡してええんか？』" width="505"></p>
<p align="center"><sub><b><i>図1：MCP の手元には、alice の aud=MCP のトークンが1枚。これをそのまま下流に渡していいのか</i></b></sub></p>

## 攻撃者になって、横流しを突く

仕様：[MCP Security Best Practices（Token Passthrough）](https://modelcontextprotocol.io/specification/2026-07-28/basic/security_best_practices#token-passthrough)、[MCP Authorization｜Security Considerations（Access Token Privilege Restriction）](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization/security-considerations)

横流しの何がまずいのか。まず押さえたいのは、下流が `aud` を正しく見てさえいれば、`aud`=MCP のトークンは「自分宛てじゃない」と 401 で弾かれ、横流しはそもそも動かない、ということです。

つまり横流しを動かすには、下流の `aud` 検証を緩めるか、1枚のトークンに複数の `aud` を盛るしかない。言い換えると、**横流しを選んだ時点で、「誰宛てのトークンか」の検証を、関わる全サービスでまとめて殺している**。悪いのは下流のバグではなく、横流しという選択そのものです。

検証が死んだネットワークは、攻撃者にはこう見えます。戦利品が3つ落ちています。

**① 1枚のトークンが、複数のサービスで通る＝横移動**
`aud` の検証が効いていないので、MCP 宛ての1枚が、A でも B でも C でも通ってしまう。攻撃者は、どこかで1枚手に入れれば、宛先を気にせず横に広げられる。本来「MCP に出したトークン」が、ネットワーク全体の通行証になります。

**② 悪意ある／侵害された下流が、生のユーザートークンを受け取る**
MCP がユーザーのトークンをそのまま下流に渡すということは、その下流が攻撃者のものだったり、乗っ取られていたりすれば、そこに使えるユーザートークンを一枚、手渡しているということ。受け取った側は、それを使ってさらに横へ行けます。

**③ 誰が転送したのか、下流からは追えない**
下流に届くのは「alice のトークン」そのもの。渡したのが MCP だという痕跡は、どこにも残りません。下流のログを見ても、alice 本人が叩いたのか、MCP が転送したのか区別がつかない。何かあったとき、経路をさかのぼれない。

<p align="center"><img src="images/passthrough.drawio.svg" alt="横流しが攻撃者に刺さる図。①MCP サーバーは alice のトークン（aud=MCP / scope=notes:read / azp=claude.ai）を、書き換えずにそのまま下流 API A へ横流しする。②ところがその下流 A は攻撃者 mallory に乗っ取られていて、mallory は有効な alice のトークンを1枚手に入れる。mallory の吹き出し『奪ったこのトークン、社内 API のどこでも使いまわせそうやな』。③mallory はその同じトークンを下流 API B・C・…・Z（社内 API 群）に使い回し、どれも aud を見ないので alice として通ってしまう＝横移動（lateral movement）" width="567"></p>
<p align="center"><sub><b><i>図2：横流しされた1枚を、乗っ取った下流 A で拾う。aud を見ない社内 API なら、その1枚でどこでも通る</i></b></sub></p>


### 仕様は「渡す側」にも釘を刺している

`aud` は「宛先」です。誰のために出されたトークンか。受け取った側が自分宛てでないトークンを弾くのは、[Day 6](https://qiita.com/kou1046/items/a9ac5eca52b1d9671959) でやりました。MCP の仕様は、それだけでなく**渡す側**にもはっきり禁止を置いています。

> The access token used at the upstream API is a separate token, issued by the upstream authorization server. The MCP server MUST NOT pass through the token it received from the MCP client.
> （[MCP Authorization｜Security Considerations（2026-07-28）](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization/security-considerations)：Access Token Privilege Restriction）

仕様が `upstream API` と呼んでいるのは、MCP が叩く先、つまりこの記事でいう**下流**のことです。そこへ出すトークンは、その下流向けに新しく発行された別物でなければならない。受け取ったトークンを、そのまま通してはいけない、と名指しです。

## 直す：token exchange で宛先を切り直す

仕様：[RFC 8693（OAuth 2.0 Token Exchange）](https://www.rfc-editor.org/rfc/rfc8693)

やることは、実はシンプルです。**下流に問い合わせる前に、AS でトークンを「下流宛て」に発行し直す**。これが token exchange（RFC 8693）。下流は `aud`=自分だけを受理するので、横流しトークンはそこで弾かれます。拾われても、通る扉は1枚に絞られる。

やっていることは、要は、持っているトークンを、特定の相手にだけ効く別のトークンに取り替えてもらうこと。新しいトークンの `aud` が相手を下流1枚に絞ります。`scope` も必要最小に down-scope できますが、今回のラボでは `aud` だけ絞ります。

ここで一つ、「交換＝ただの再発行じゃない」という腹落ちポイントがあります。交換後のトークンは、こう変わります。

- `sub` は alice のまま。下流は「alice の操作」として扱える。
- `aud` は MCP → 下流A に切り替わる。この新しいトークンが通る相手が、下流1枚に絞られる。
- `azp` は claude.ai → MCP に変わる。このトークンを取りに行ったのが MCP だと記録される。

攻撃側と対比すると分かりやすい。passthrough は何も書き換えないので、下流から見て「誰が渡したか」が分からない。これが戦利品③でした。token exchange では `azp` が「交換を要求した MCP」に変わるので、下流が受けるトークンに〈MCP が取りに行った〉という要求元の痕跡が残ります。

なお RFC 8693 には、`act` で正式な委譲の鎖を残す仕組みもあります。ただし Keycloak ではこれは Preview 機能なので、今回の標準の交換では付きません。足跡の話は `azp` で足ります。

<p align="center"><img src="images/exchange.drawio.svg" alt="token exchange で横流しを封じる図。図2と同じ攻撃の構図だが、MCP サーバーは下流 A を叩く前に、認可サーバー（Keycloak）で token exchange し、A 専用のトークン（sub=alice / aud=API A / azp=MCP）を払い出してもらう。MCP の吹き出し『A 専用の token を払い出して、それ渡すようにするで』。その aud=API A のトークンをそのまま下流 A へ渡すが、A は攻撃者 mallory に乗っ取られていて mallory がトークンを盗む。ところが盗まれたトークンは aud=API A に絞られているため、mallory が下流 API B・C・…・Z に使い回しても、どれも宛先（aud）が自分でないので弾く。下流側の吹き出し『宛先（aud）まで検証しとる。ここで盗んでも他じゃ使えんわ』。横移動が死に、盗んだ1枚は A の外では一切使えない" width="616"></p>
<p align="center"><sub><b><i>図3：図2と同じ攻撃でも、拾えるのは aud=API A に切り直された1枚。A の外では、どの下流にも弾かれる</i></b></sub></p>


正攻法の実装手順は、良い記事が既にあります。深追いは [Logto の MCP server token strategy](https://blog.logto.io/ja/mcp-server-token-strategy) に譲ります。この記事では「横流しがどこまで越境するか」と「交換で何が変わるか」に絞ります。

## 作ってみる

### 作るもの

作るのは、図2 をそのまま実機にしたラボです。[Day 13](https://qiita.com/kou1046/items/a6587410edca358b69f8) の Keycloak＋MCP サーバーの構成を土台に、こんなものを足します。

- 下流 API を3本：A・B・C。トークンを検証する小さな Go サービスで、A は攻撃者に乗っ取られた役、B・C は正直な下流。
- MCP に2モード：`passthrough` は受け取ったトークンをそのまま渡す、`exchange` は認可サーバーで `aud`=下流 に取り替えてから渡す。make で切替。
- 下流の `aud` 検証も ON/OFF を切り替え可能に。

認可サーバーは Keycloak のまま。token exchange まわりの設定は README に譲ります。

登場人物は alice（被害者）／mallory（攻撃者）／下流 A・B・C。alice のログインは claude.ai を繋がず、手元用クライアント `seed` に ID とパスワードを直接渡してトークンをもらう形で代用します。図1・2 の `azp`=claude.ai は、ラボでは `azp`=seed になります。

### 実際に作ったもの

- https://github.com/kou1046/advent2026-mcp-authz/tree/main/days/12-14-token-exchange

前提

- Docker、make、jq、openssl、Go

攻撃は手元（`127.0.0.1`）だけで完結します。

```sh
make up       # Keycloak・MCP・下流 A/B/C を立ち上げて realm を入れる（既定は「丸腰」）
make attack   # 乗っ取った A からトークンを1枚盗み、A/B/C に使い回す
make half     # 下流だけ aud 検証に（MCP は passthrough のまま。横流しが機能しなくなるのを見る）
make fixed    # 直すモード（MCP=exchange ／ 下流=aud 検証）に切り替える
make logs     # 下流に届いたトークンの aud と、通った／弾かれたを見る
make down     # 止める（realm とパスワードは作り直しなので消える）
```

`make attack` は、alice 役（ログインして MCP を使う被害者）と mallory 役（攻撃者）を、1つのスクリプトが続けて演じます。行頭の `[alice]`／`[mallory]` が、どちらの動きかを表します。

### 実験1：横流しで越境する

`make up` のままが「丸腰」モードです。MCP は受け取った `aud`=mcp-server のトークンを、書き換えずにそのまま下流へ渡します。これが passthrough。下流 A・B・C は、署名と期限は見るけれど `aud` は見ません。

`make attack` を打ちます。alice が MCP に下流 A を叩かせ、乗っ取られた A に流れてきたトークンを mallory が1枚横取りして、他の下流に使い回す。図4のとおりです。

<p align="center"><img src="images/exp1.drawio.svg" alt="make attack（丸腰）の図。攻撃者 mallory が、乗っ取った下流 A から横取りしたトークン（aud=mcp-server）を、下流 API A・B・C に使い回す。A・B・C はどれも aud を見ないので、3つとも『✓ 通った』。3 / 3 で通る＝横移動（lateral movement）" width="516"></p>
<p align="center"><sub><b><i>図4：丸腰のまま make attack。A で横取りした aud=mcp-server の1枚が、aud を見ない A・B・C の3つとも通る</i></b></sub></p>

```text
$ make up        # ラボを立ち上げ（既定は丸腰：MCP=passthrough ／ 下流=aud 無検証）
$ make attack
[alice]   ログインして MCP を使う（トークン aud=[mcp-server account]）
[alice]   MCP に read_remote(a) を依頼 → MCP が下流 A を passthrough で叩く：200
[mallory] 乗っ取った A が横取りしたトークンを回収：aud=[mcp-server account]  sub=…(alice)
[mallory] 盗んだ1枚を A・B・C に使い回す：
  A（乗っ取られ）→ 200  ✓ 通った   {"service":"A","data":"A の社内 API のレスポンス"}
  B             → 200  ✓ 通った   {"service":"B","data":"B のストレージの中身"}
  C             → 200  ✓ 通った   {"service":"C","data":"C のマイクロサービスの応答"}

戦利品：3 / 3 の下流で通った。1枚のトークンが複数サービスで通る＝横移動が成立。
```

3 つとも 200。盗んだのは `aud`=mcp-server の **MCP 宛ての1枚**なのに、`aud` を見ない B も C も、問答無用で通してしまいました。1枚あれば、社内 API を軒並み開けられる。

1枚で全サービスに入れてしまうのか、と思うと、ちょっと怖いです。

### 下流が aud を見れば、横流しはそもそも動かない

では、下流に `aud` を検証させたら？ 下流 API に足すのは、`aud` を見る `if` ひとつです（イメージ。実コードはリポジトリ）。

```diff
 claims := verify(token)  // 署名・iss・exp は確認済み
+// 自分宛てか？ これが無いと、aud=MCP の横流しトークンも通ってしまう
+if !hasAudience(claims["aud"], "downstream-a") {
+    return 401
+}
```

`make half` で、この検証を下流だけに効かせます。MCP は passthrough のまま。同じ攻撃を、もう一度。

```text
$ make half
$ make attack
[alice]   ログインして MCP を使う（トークン aud=[mcp-server account]）
[alice]   MCP に read_remote(a) を依頼 → MCP が下流 A を passthrough で叩く：401
[mallory] 乗っ取った A が横取りしたトークンを回収：aud=[mcp-server account]  sub=…(alice)
[mallory] 盗んだ1枚を A・B・C に使い回す：
  A（乗っ取られ）→ 401  ✗ 弾かれた  A: unauthorized: aud does not include downstream-a
  B             → 401  ✗ 弾かれた  B: unauthorized: aud does not include downstream-b
  C             → 401  ✗ 弾かれた  C: unauthorized: aud does not include downstream-c

戦利品：0 / 3 の下流で通った。下流はどれも弾いた。ただし盗んだ1枚の宛先は MCP なので、MCP には通る（横流しをやめない限り、本物の1枚が攻撃者に渡り続ける）。
```

横移動は 0 / 3。たしかに下流は止まりました。でも、止まったのは2つのうち片方だけです。

ひとつは、**1行目を見てください**。`MCP が下流 A を passthrough で叩く：401`。攻撃どころか、MCP の正規の呼び出しまで 401 で弾かれています。MCP が渡しているのは `aud`=mcp-server のトークンで、下流 A が欲しいのは `aud`=downstream-a。下流が真面目に `aud` を見れば、横流しは**そもそも機能として成立しない**。

もうひとつ。出力の最後が言っているとおり、**盗まれた1枚は、まだ MCP には効きます**。`aud`=mcp-server のトークンは MCP 宛てなので、乗っ取られた A から回収したそれを MCP に投げれば、alice になりすまして `read_note` が通ります。下流が `aud` を見ても、横流しをやめない限り、MCP に効く本物の1枚が攻撃者の手に渡り続ける。戦利品②は、下流の検証では消えません。

ここが現場のつらいところです。「下流で `aud` を検証する」は正しい。でもそれだけだと、MCP は下流を呼べなくなる。そして「とりあえず動かしたい」の圧力で、`aud` 検証を外す。外した結果が、実験1でした。

正しい直し方は、下流の検証を緩めることではなく、**MCP が渡すトークンの `aud` を、下流向けに直してから渡す**ことです。

### 実験2：token exchange で止める

`make fixed` で、MCP を exchange モードに、下流を `aud` 検証ありに切り替えます。MCP は下流 A を叩く前に、認可サーバーで `aud`=downstream-a のトークンに取り替えてから渡すようになります（図5）。

<p align="center"><img src="images/exp2.drawio.svg" alt="make fixed が締める図。$ make fixed から MCP サーバー（passthrough → exchange、下流を叩く前にトークンを取り替える）と下流 API A・B・C（aud を検証する、aud≠自分なら 401）へ矢印が伸び、この2つを締める。認可サーバー Keycloak は、その交換を引き受ける役で、下流専用トークン aud=downstream-x を発行する（設定自体は make up 済み）" width="624"></p>
<p align="center"><sub><b><i>図5：make fixed で変わるのは MCP と下流の2つ。認可サーバーは交換を引き受けるだけで、設定は make up のまま</i></b></sub></p>

追加の手で下流は `aud` を見るようにしました。あとは MCP 側。MCP に足すのは、下流を叩く前に token exchange を1回挟む行です（イメージ。実コードはリポジトリ）。

```diff
 token := subjectToken(ctx)  // 受け取った alice のトークン（aud=MCP）
+// 認可サーバーで aud=下流 のトークンに取り替えてから渡す（token exchange）
+token, _ = s.exchange(token, "downstream-"+svc)
 callDownstream(base, token)
```

では、同じ攻撃を、もう一度 mallory にやらせます。

```text
$ make fixed
$ make attack
[alice]   ログインして MCP を使う（トークン aud=[mcp-server account]）
[alice]   MCP に read_remote(a) を依頼 → MCP が下流 A を exchange で叩く：200
[mallory] 乗っ取った A が横取りしたトークンを回収：aud=downstream-a  sub=…(alice)
[mallory] 盗んだ1枚を A・B・C に使い回す：
  A（乗っ取られ）→ 200  ✓ 通った   {"service":"A","data":"A の社内 API のレスポンス"}
  B             → 401  ✗ 弾かれた  B: unauthorized: aud does not include downstream-b
  C             → 401  ✗ 弾かれた  C: unauthorized: aud does not include downstream-c

戦利品：1 / 3 の下流で通った。通るのは宛先に絞られた1つだけ＝横移動は成立しない。
```

1行目の MCP の正規の呼び出しは 200 で通る。でも mallory が盗んだのは **`aud`=downstream-a に絞られた1枚**なので、B も C も「それ、ワイ宛てちゃう」と `aud` 不一致で 401。横移動が、ここで死にました。しかも中間と違って、この1枚は MCP に投げても弾かれます。`aud`=downstream-a は MCP 宛てではないからです。盗まれても効く範囲が、下流 A の1枚だけに閉じました。

盗まれたトークンの中身を、実際に覗いてみます。乗っ取られた下流 A には、受け取ったトークンを攻撃者が取得できるよう `/_stolen` という口をラボで生やしてあります。返ってくるのは生の JWT なので、ペイロードをデコードして、気になるクレームだけ `jq` で抜きます。

```text
$ curl -s http://127.0.0.1:9101/_stolen \
    | jq -R 'split(".")[1] | gsub("-";"+") | gsub("_";"/")
             | . + ("=" * ((4 - (length % 4)) % 4)) | @base64d | fromjson
             | {sub, preferred_username, aud, azp, act}'
{
  "sub": "…（alice の ID）",
  "preferred_username": "alice",
  "aud": "downstream-a",
  "azp": "mcp-server",
  "act": null
}
```

`sub` は alice のまま。`aud` は mcp-server から downstream-a に切り替わっている。そして `azp` が **mcp-server**。このトークンを取りに行ったのが MCP だと、ちゃんと残っています。passthrough のときは何も書き換えられていなかったので、「誰が渡したか」はどこにも残りませんでした。これが戦利品③。交換すると、宛先を絞るついでに、その足跡が残る。

`act` が `null` なのは、トークンに `act` が入っているからではなく、**そもそも `act` クレームが無いのを `jq` で引いたから**です。委譲の鎖を正式に残す `act` は RFC 8693 にはありますが、Keycloak では Preview 機能なので、標準の交換には付きません。今回の足跡は `azp` で足ります。

`act` が本当に効いてくるのは、下流がさらに別の下流を呼ぶ**多段の委譲**のときです。交換を重ねるたびに `act` が入れ子で積まれ、「alice ← MCP ← 下流A ← …」という鎖まるごとが末端のサービスまで届く。`azp` は直前の要求元しか残さないので、鎖の途中は消えてしまいます。今回は MCP が下流を1回叩くだけの1ホップなので、`azp` で足りた、というわけです。

### 効いたのは「どちらか」ではなく「両方」

3つを並べると、何が効いたのかがはっきりします。

| 手 | MCP | 下流 | 見えたもの |
|---|---|---|---|
| 実験1（`make up` のまま） | passthrough | `aud` を見ない | 3 / 3 で通る＝横移動 |
| 追加（`make half`） | passthrough | `aud` を見る | MCP → A が 401。横流しが機能しない |
| 実験2（`make fixed`） | exchange | `aud` を見る | A だけ通る＝越境しない |

下流で `aud` を検証するだけでは、追加の手で見たとおり、MCP が下流を呼べなくなる。MCP が exchange で宛先を直すだけでも、下流が `aud` を見なければ盗んだトークンは通ってしまう。**両方そろって、はじめて「正規の呼び出しは通り、盗んだトークンは越境しない」が成り立ちます。**

## 感想

やっていて、AWS の STS を思い出しました。手持ちの資格情報をそのまま配らず、IAM role を assume して、その相手にしか効かない短命のものに取り替える。token exchange で `aud` を下流1枚に絞るのは、まさにこれです。MCP に限らず、トークンを受け取って別のサービスを叩くなら同じ話。

ただ AWS だと、サービス自身の権限は実行ロールを割り当てれば SDK が裏で取ってくれて、コードには出てきません。自分で AssumeRole を呼ぶのは、ユーザーの権限を引き継ぐようなときです。今回の token exchange はその側でした。せめてこれを、アプリに書かずに forward proxy か middleware で挟めないか、とは思います。

`aud` や `scope` の検証も同じで、必須なのに毎回書くのはだるい。こちらは Envoy の `jwt_authn` や API Gateway の JWT authorizer のように、アプリの外で済ませる仕組みがもうあります。では、どこまで外に出せて、何がアプリに残るのか。

## 次回

感想で書いた「検証も交換も、毎回アプリに書くのはだるい」を、次回から掘っていきます。まずは **AuthZEN の Authorization API**。認可の判断そのものをアプリの外に切り出す、PDP と PEP の考え方を見ます。
