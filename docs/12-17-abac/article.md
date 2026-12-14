---
title: RBAC / ReBAC / ABAC は選ばず、組み合わせる。OpenFGA で期限つき共有を作ってみる
tags: MCP RBAC ReBAC ABAC OpenFGA
---

## 今日の問い

ここまでで、ロールで「できること」を決める RBAC（[Day 15](https://qiita.com/kou1046/items/057f506ac2f959e09589)）と、「どのリソースに関われるか」を決める ReBAC（[Day 16](https://qiita.com/kou1046/items/bd2470b2fe8ff5c2443f)）を作ってきました。もう一つ、属性と条件で決める ABAC もあります。

今日はいったん RBAC / ReBAC / ABAC の使い方を整理して、組み合わせないと実現できない認可を試してみます。

**RBAC / ReBAC / ABAC、結局いつどれを使い、どう混ぜていくのがいいのでしょうか。**

## TL;DR

- 認可は「何で決まるか」で道具を選ぶ。役割なら RBAC、リソースとの関係なら ReBAC、その場の値（時刻・金額・IP）なら ABAC。
- 3つは選ぶものではなく、重ねるもの。ReBAC は RBAC も表現できるが、「管理者は全部できる」のような一律の権限は、トークンの role に残すほうが楽。
- ReBAC と ABAC を組み合わせて、期限つきの共有を OpenFGA で作った。
- ただし、組み合わせは楽ではない。ReBAC は認可にドメインを持ち込むので、関心の分離と引き換えになる。

## 認可は何で決まるか

3つを見分けるコツは、ひとつです。「その認可は、何で決まるか」。決め手が違えば、向いている道具も変わります。

| 方式 | 決め手 | 向いている状況 | 別の方式が要る状況 |
|---|---|---|---|
| RBAC | その人の役割 | 「誰が何をできるか」が職務で決まり、リソースを区別しなくてよい | リソース1つごとに権限が違う |
| ReBAC | その人とリソースの関係 | 共有・所有・階層のように、リソースごとに権限が違う | リクエストごとの値で決まる（時刻・金額・場所など） |
| ABAC | 人・リソース・状況の属性と、その条件式 | 「営業部が、平日の業務時間に、社内から」のような条件の掛け合わせ | 「誰が何を見られるか」を一覧したい |

- RBAC は「その人の役割」だけで決まる。ロールにアクション（操作）が結びつき、そのアクションは全リソースに一律で効く（[Day 15](https://qiita.com/kou1046/items/057f506ac2f959e09589) がこれ）。
- ReBAC は「その人とリソースの関係」で決まる。ユーザーとリソースが関係で結びつき、その関係はリソースごとに効く（[Day 16](https://qiita.com/kou1046/items/bd2470b2fe8ff5c2443f) がこれ）。
- ABAC は「その場の属性・条件」で決まる（「平日の業務時間だけ」「10万未満なら」）。表現力は一番だが、判定のたびに属性を集める必要がある。

RBAC と ReBAC の違いは、粒度で見るとはっきりします。

<p align="center"><img src="images/decider.drawio.svg" alt="2段の図。上段 RBAC：3人のユーザーが『ロール（reader）』に集約され、『操作（read）』を経て、全リソース（note:1/2/3）に一律に矢印が伸びる（粒度が粗い）。下段 ReBAC：各ユーザーが特定の note に『owner』『viewer』などの関係で個別につながる（きめ細やか）。" width="589"></p>
<p align="center"><b><i>図1：RBAC はロールが操作を決め、どの note にも一律（粒度が粗い）。ReBAC はユーザーとリソースの関係で、1枚ずつ決まる（きめ細やか）</i></b></p>

この先は、ReBAC が RBAC とどこまで重なり、ABAC とどこで分かれるのかを見ていきます。

## ReBAC は RBAC を表現できる

[Day 16](https://qiita.com/kou1046/items/bd2470b2fe8ff5c2443f#%E9%96%A2%E4%BF%82%E3%81%AF%E3%81%A4%E3%81%AA%E3%81%92%E3%82%89%E3%82%8C%E3%82%8B) で、ReBAC はユーザーの集合も表現できることを示しました。

RBAC も、複数のユーザーを一つの役割に束ねている点では同じです。なので、ReBAC のタプルで RBAC を素直に表現できます。

<p align="center"><img src="images/role-group.drawio.svg" alt="2段の図。上段 ReBAC：alice が『member』で team:eng（グループ）につながり、team:eng が『viewer』で note:1 につながる。下段 RBAC：alice が『member』で role:editors（ロール）につながり、role:editors が『viewer』で note:1 につながる。どちらも中間のまとまり（グループ／ロール）を経由し、同じ member／viewer の形で note に効く、という対比。" width="596"></p>
<p align="center"><b><i>図2：ReBAC のグループ（team:eng）も、RBAC のロール（role:editors）も、同じ「中間のまとまりを member/viewer で経由する」形。ロールはグループの一種なので、ReBAC の中にそのまま収まる</i></b></p>

```
note:1 # viewer @ role:editors#member   ← リソースにグループを付与
role:editors # member @ user:alice       ← グループの中身
```

「人 → 役割 → リソース」の鎖で、1本付与すれば役割に属する全員に効きます。「じゃあ RBAC いらなくね？」と誰もが思うことでしょう。

ただし、意味するところが違います。図2で示した ReBAC の group（team:eng）は所属です。その人が組織やプロダクトで何者か。

それに対して role は「能力」です。その人が何ができるか。所属（何者か）とは別の軸で、システムとしては同じ userset でも、メンタルモデルは別物。

ここが効いてきます。role は能力なので、特定のリソースに紐付かず横断的になりがちです。「管理者は全部できる」のように、どのリソースでも一律に効く＝ global な役割。

これをリソース単位のタプルで表そうとすると、`note:1#admin@…`、`note:2#admin@…` …と、メモを作るたびに1本ずつ足すことになる。global な「全部できる」を、リソースごとの関係に無理やり落とすと、本数が膨らみます。

また、[Day 16](https://qiita.com/kou1046/items/bd2470b2fe8ff5c2443f) の感想でも言いましたが、OpenFGA のような関係ストアに、DB との整合性を保ちつつ関係を保存するのも手間です。

なので実務の落としどころはこう。

- global な能力（admin など）は、トークンの claim（role）として持ち、アプリで検証する。OpenFGA には入れない。
- リソースに紐付く所属（「このプロジェクトのメンバー」など）だけ、ReBAC のグループにする。

「ReBAC で RBAC を表現できる」のは本当。でも「全部 ReBAC にするとオーバースペックで、管理が大変」。そういう話でした。

> **Tip**：トークンの役割を OpenFGA に保存せず、判定のときだけ渡す手もあります（Contextual Tuples）。同期の仕組みを作らずに済む代わり、トークンが切れるまでは、役割を外しても通り続ける弱点があります。

## 動的な条件は ABAC

では ABAC はどうか。これも ReBAC で表現できるか、というと、一部はできて、一部はできません。

分かれ目は「保存できるか」です。部署や所属のような保存された属性なら、実は関係として持てます。「alice は営業部」も `dept:sales#member@alice` と書ける。

できないのは、リクエストごとに決まる値です。「いま何時か」「金額はいくらか」「どこから来たか」。

これらは保存された事実ではなく、リクエストごとに変わります。だから「平日の9〜17時だけ閲覧できる」ような条件は、関係のタプルには落とせません。

なので、動的な条件まで判定に入れるなら、ABAC の出番です。ReBAC の関係はそのままに、そこへ条件を1つ添えるイメージ（次の図）。

<p align="center"><img src="images/condition.drawio.svg" alt="条件ゲートの図。bob から『viewer』の矢印が六角形の『条件：now &lt; 期限 ?』ゲートに入り、満たせば note:1 へ通る。上に2つの吹き出し：ReBAC が『この人、この note には viewer らしいで』と関係を、ABAC が『今何時や？期限内なら通したる』と条件を、判定時にゲートへ渡す。関係は保存したまま、その場の値で通すかどうかが決まる。" width="656"></p>
<p align="center"><b><i>図3：ReBAC が関係（viewer）を、ABAC が条件（now &lt; 期限）を担う。関係は保存したまま、その場の値で開閉する条件を添える。期限内なら通り、過ぎれば弾く</i></b></p>

## どう組み合わせるか

ここまでで、答えはだいたい見えています。RBAC / ReBAC / ABAC は対立する概念ではなく、適材適所で組み合わせればいいでしょう。

- その人の役割で制御したい → RBAC。トークンの role claim を検証する。
- その人とリソースの関係で制御したい → ReBAC。OpenFGA のタプルで。
- その場の条件（IP や時刻）で制御したい → ABAC。リクエストの値を判定時に渡す。

1つのリクエストが、3つ全部を通ることもあります。「writer であること（RBAC）」かつ「このメモの閲覧者であること（ReBAC）」かつ「共有の期限内であること（ABAC）」。それぞれ別の「何で決まるか」を見ているだけです。

逆に、ReBAC / ABAC は毎回走るとは限りません。特定のリソースを指さない操作、新規作成などは、役割だけ見ればいいので RBAC の制御のみでいいでしょう。

<p align="center"><img src="images/mix.drawio.svg" alt="縦のパイプライン図。上にユーザーが note を見て『この note 見たいんやけど』と言う吹き出し。その下、『リクエスト（この人／この note／いま）』→ 点線枠『トークン・アプリ』の中の『RBAC：writer か？』→ ✓ →『必要に応じて』と添えられた点線枠『関係＋条件エンジン』の中の『ReBAC：viewer か？』→ ✓ →『ABAC：期限内か？』→ ✓ →『許可』。どれか1つでも × なら拒否（AND）。" width="437"></p>
<p align="center"><b><i>図4：1リクエストを決め手ごとに重ねて判定する。RBAC（役割）はトークン側、ReBAC（関係）と ABAC（条件）は関係＋条件エンジン側（OpenFGA など）。全部通れば許可、どれか1つでも × なら拒否（admin のような「全部通す」近道＝OR は描いていない）</i></b></p>

具体的にどう RBAC / ReBAC / ABAC をアーキテクチャに組み込むかは腕の見せ所です。ReBAC は OpenFGA、ABAC は OPA やアプリケーションで自前で組み込むなど、いろんなやり方があると思います。

ちなみに OpenFGA は Conditions という仕組みを使えば、関係のタプルに条件を添えられるため、ReBAC / ABAC を OpenFGA 単一のエンジンで実現できるみたいです。便利ですな。

## 作ってみる：時間制限つき共有

### 作るもの

参考：[OpenFGA Conditions](https://openfga.dev/docs/modeling/conditions)

最後に足すのは、時間制限つきの共有です。「この note を ◯秒だけ `viewer` として貸す」。期限が切れたら、黙って見えなくなる。

<p align="center"><img src="images/story.drawio.svg" alt="ユーザーストーリー図。alice が note:n2 の owner。alice の吹き出し『10秒だけ carol にも共有したる』。alice から carol へ下を通る点線で『note:n2 を 10秒だけ共有（viewer・期限つき）』、carol から note:n2 へ『viewer（期限つき）』の矢印。下に時間の流れ：左『期限内（〜10秒）：✓ carol は読める（一覧 [n2]）』→『10秒経過』→ 右（赤）『期限切れ（10秒〜）：✕ 見えない（一覧 []・点チェックも落ちる）』。" width="561"></p>
<p align="center"><b><i>図5：alice が carol に note:n2 を10秒だけ貸す。期限内は読めて一覧にも出るが、10秒経つと黙って見えなくなる（点チェックも一覧も落ちる）</i></b></p>

ここで新しいエンジンは足しません。先ほど言及した OpenFGA の Conditions を使って、ABAC の「いま期限内か」を表現します。[Day 16](https://qiita.com/kou1046/items/bd2470b2fe8ff5c2443f) の `model.fga` に条件を書き足すだけ。

```
define viewer: [user, user with non_expired_grant, team#member] or editor

condition non_expired_grant(current_time: timestamp, grant_time: timestamp, grant_duration: duration) {
  current_time < grant_time + grant_duration
}
```

決めることは3つ。

- 期限をどこに持つか。共有のとき `grant_time`（共有した時刻）と `grant_duration`（有効期間）をタプルに保存する。
- 「いま何時か」を誰が渡すか。これは保存せず、判定の瞬間に PDP が `current_time` として渡す。
- 「いま見れるメモの一覧」（Search → ListObjects）はどうなるか。期限内なら一覧として現れる、そうでなければ結果に現れないのを期待。

### 実際に作ったもの

- https://github.com/kou1046/advent2026-mcp-authz/tree/main/days/12-17-abac

前提

- Docker、make、jq、openssl、Go

[Day 16](https://qiita.com/kou1046/items/bd2470b2fe8ff5c2443f) のラボに増築した形です。すべて手元（`127.0.0.1`）だけで完結します。

```sh
make up      # OpenFGA・Postgres・Keycloak・PDP・MCP(PEP) を立ち上げる（alice / bob / carol を用意）
             # store と authorization model（条件つきの DSL）は MCP が起動時に OpenFGA へ入れる
make share   # alice が carol に「10秒だけ」viewer 共有（期限つき）。貸した直後は carol が読める
make exp     # carol が自分の見れるメモを読む（read-only）。時間をおいて叩き直すと結果が変わる
make logs    # MCP → PDP → OpenFGA の流れをログで見る（eval / search の now= もここ）
make down    # 片づけ（memory datastore なので関係も消える）
```

### 試してみる

`make up` で [Day 16](https://qiita.com/kou1046/items/bd2470b2fe8ff5c2443f) の構成（OpenFGA・PDP・MCP）がそのまま立ちます。今日の主役である期限つき共有だけ動かします。

その後、`make share` で、alice が note=n2 を carol に 10秒だけ viewer として貸します。

今回、トークンは「誰か」を確かめるためだけに使います。認可は ReBAC の関係＋ABAC の条件で全部決まるので、RBAC（図4 の1段目）は、このシナリオでは出番なしです。

<p align="center"><img src="images/seq-share.drawio.svg" alt="共有のシーケンス図。参加者は alice・MCP サーバー（PEP）・自作 PDP・OpenFGA。① share_note(n2, to=carol, 10s) → ② can_share ? → ③ Check(owner)〔ReBAC の枠〕 → ④ yes → ⑤ decision: true → ⑥ Write viewer@carol（+ 条件 non_expired_grant）〔ABAC の枠〕。注記『grant_time ＋ grant_duration を保存＝期限はここ』。⑦ 共有した。" width="630"></p>
<p align="center"><b><i>図6：共有。owner を確かめ（ReBAC）、期限（grant_time ＋ grant_duration）を添えたタプルを書く（ABAC）</i></b></p>

期限を添えたタプルが OpenFGA に書かれます。

```text
$ make share
=== alice：共有するメモを作る（owner） ===
  write_note                    → ✓ 許可  # note=n2
=== alice：note=n2 を carol に 10秒だけ viewer 共有（期限つき＝ABAC） ===
  share_note n2 to=carol for=10s → ✓ 許可  # あと 10秒で切れる
```

OpenFGA に書かれたのは、ふつうの viewer タプルに条件を1つ添えたものです。

```text
note:n2 # viewer @ carol  （condition: non_expired_grant, grant_time=…, grant_duration=10s）
```

タプルに書き込むため、PEP（MCP）が OpenFGA に投げた Write のリクエストを見てみます。
期限（`grant_time` と `grant_duration`）がタプルに乗っているのがわかります。

```text
# PEP（MCP）→ OpenFGA：Write（期限つきの viewer タプルを書く）
POST /stores/{store}/write
{
  "writes": { "tuple_keys": [ {
    "user": "user:carol",
    "relation": "viewer",
    "object": "note:n2",
    "condition": {
      "name": "non_expired_grant",
      "context": { "grant_time": "2026-12-13T08:23:10Z", "grant_duration": "10s" }
    }
  } ] }
}

# OpenFGA → PEP の response（書けた）
{}
```

次は carol になりきって共有されたメモをみてみましょう。

読むときの流れはこう。ReBAC（viewer）と ABAC（期限）が同じ OpenFGA の Check の中で動きます。

<p align="center"><img src="images/seq-judge.drawio.svg" alt="判定のシーケンス図。参加者は carol・MCP サーバー（PEP）・自作 PDP・OpenFGA。① read_note(n2) → ② can_read ? → ③ Check(viewer, now)〔ReBAC ＋ ABAC の枠〕。注記『current_time ＜ grant_time ＋ grant_duration ?』。④ 期限内=yes ／ 期限切れ=no → ⑤ decision: true ／ false → ⑥ 読める ／ 見えない。関係と条件が同じ Check の中で一緒に効く。" width="637"></p>
<p align="center"><b><i>図7：判定。関係（viewer）と条件（current_time ＜ 期限）が、同じ Check の中で一緒に効く。PDP が渡す now で、期限内なら通り、過ぎれば落ちる</i></b></p>

`make exp` を叩くと、期限内（10秒以内）なら、carol はメモを読めます。

```text
$ make exp      # 共有の直後
=== carol：自分の見れるメモを読む（read-only） ===
  read_note（一覧）             → ✓ 許可  # 見れる=[n2]
  read_note n2                  → ✓ 許可  # 期限内なので読める
```

ここで10秒ほど待って、同じ `make exp` をもう一度叩きます。

```text
$ make exp      # 共有から 10秒すぎたあと
=== carol：自分の見れるメモを読む（read-only） ===
  read_note（一覧）             → ✓ 許可  # 見れる=[]（n2 はもう出ない）
  read_note n2                  → ✗ 拒否  # 期限切れ＝同じ関係でも通らない
```

タプルは1本も消していません。なのに、一覧から n2 が消え、名指しの read も弾かれる。関係はそのまま、時刻だけで裏返りました。

`make exp` は何度でも叩けるので、10秒以内なら ✓、過ぎれば ✗。同じコマンドの結果が、時間で変わります。

PDP が OpenFGA に投げていたのは、こういう Check です。

```text
# 期限内：PDP → OpenFGA の Check（current_time=…:13Z）
POST /stores/{store}/check
{
  "authorization_model_id": "{model}",
  "tuple_key": { "user": "user:carol", "relation": "viewer", "object": "note:n2" },
  "context": { "current_time": "2026-12-13T08:23:13Z" }
}
→ { "allowed": true }

# 期限切れ：同じ Check で current_time を …:22Z に変えただけ
{
  "tuple_key": { "user": "user:carol", "relation": "viewer", "object": "note:n2" },
  "context": { "current_time": "2026-12-13T08:23:22Z" }
}
→ { "allowed": false }
```

`tuple_key`（関係）はそのままで、違うのは PDP が都度挿入している `context.current_time` だけ。期限内なら `allowed: true`、10秒すぎた期限切れだと `allowed: false` で返っているのがわかります。

carol が見れるメモの一覧は ListObjects。これも PDP が `current_time` を渡すので、期限切れは逆引きから外れます。

```text
# 一覧：PDP → OpenFGA の ListObjects（同じ current_time）
POST /stores/{store}/list-objects
{
  "authorization_model_id": "{model}",
  "type": "note", "relation": "viewer", "user": "user:carol",
  "context": { "current_time": "2026-12-13T08:23:22Z" }
}

# OpenFGA → PDP の response（期限切れは入らない）
{ "objects": [] }
```

ほとんど OpenFGA の機能だけで複雑な条件の一覧を取得できました。自前で作ろうと思うとめちゃくちゃ苦労しそう。

ただしタプル自体は OpenFGA に残ります。残ったままだと、同じ相手に貸し直せません（同じタプルは二度書けない）。ラボでは、古いタプルを消してから書くようにしています。本番なら、期限切れのタプルを消すバッチを別で回すことになりそうです。

## 感想

RBAC / ABAC は、認可をプロダクトから切り離しやすいです。

ロールもポリシーも、プロダクトを横断した共通概念として形成されやすく、認可基盤はプロダクトの中身をほぼ知らなくていい（ABAC だけは、判定に渡す属性はプロダクト側が用意しますが）。

ReBAC は逆で、宣言ファイル `model.fga` はドメインスキーマそのもの、タプルはその実データです。ReBAC のウリである表現力は「関心の分離」を捨てて買っています。

痛し痒しで、プロダクトチームが自分の言葉で保護を書ける強みと、認可基盤がドメインを抱え込む重さは、同じコインの裏表。

また、それぞれの方法を組み合わせれば適材適所だけど、認可エンジンが増えるほどポリシーの置き場所（token / OpenFGA / OPA…）が散っていきます。`model.fga` は認可チームではなくプロダクトチームが管理することになるのでしょうか。

結局どれも「認可とプロダクトの境界をどこに引くか」の話で、[Day 15](https://qiita.com/kou1046/items/057f506ac2f959e09589) で考えた、どこまでを認可基盤（PDP）に持たせ、どこからをアプリが握るか、という話にまた戻ってきました。ここはまだ、答えを持っていません。

## 次回

今日まで作ってきたのは、認可の中身（RBAC / ReBAC / ABAC で何を見るか）でした。判定そのものは自作 PDP に出しましたが、トークンの検証と「PDP に聞いてから通す」PEP は、まだアプリ（MCP）の中にあります。

認可は毎回必須とされているのに、アプリケーションチームが毎回意識してコードに組み込まないといけないのはなんだか癪です。

次回は、認可処理をアプリケーションではなくインフラに寄せられないか試してみます。

## 参考文献

- OpenFGA 公式「ABAC vs ReBAC」（OpenFGA does both、OPA はインフラ層の線引き）：https://openfga.dev/docs/learn/abac-vs-rebac
- OpenFGA 公式「Conditions」（CEL・temporal の例）：https://openfga.dev/docs/modeling/conditions
- OpenFGA サンプルストア（temporal-access、ip-based-access など）：https://github.com/openfga/sample-stores
- RBAC vs ABAC vs ReBAC 選び方ガイド：https://guptadeepak.com/ciam-compass/guides/rbac-vs-abac-vs-rebac/
- OPA vs OpenFGA 技術比較：https://madappgang.com/blog/opa-vs-openfga-a-comprehensive-technical-compariso/
- ReBAC × Policy as Code（OpenFGA / Cedar / OPA）：https://iamroadmap.com/article/rebac-and-policy-as-code-fine-grained-authorization-with-openfga-cedar-opa
- CNCF「policy languages 入門」（判断エンジンの整理）：https://www.cncf.io/blog/2024/05/21/love-hate-and-policy-languages-an-introduction-to-decision-making-engines/
- 認可アーキテクチャ（PEP/PDP・エンジン選定）：https://bmf-tech.com/posts/authorization-architecture-models-engines/
