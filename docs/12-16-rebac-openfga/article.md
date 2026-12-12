---
title: ReBAC の使い所を整理。OpenFGA を最小の MCP サーバーで試す
tags: MCP ReBAC OpenFGA Zanzibar Authorization
---

## 今日の問い

とあるユーザーが、リソースを他のユーザーに共有するアプリの認可は、複雑なものになりがちです。

たとえば Google Drive。あるファイルは閲覧者、別のは編集者、また別のはそもそも見えない。「このファイルに、あなたがどう紐づいているか」で決まります。

そのファイルに対して「閲覧だけできる人」なのか「編集もできる人」なのか、誰がどう関われるかの情報が、ファイルごとに要ります。

メモ帳アプリで考えると、ここで素朴なやり方は詰まります。「このメモは誰のもので、誰に共有されているか」を知るには、メモを先に引っこ抜くしかありません。

つまり、一度メモをとってきて、「このメモは...キミは閲覧者だから編集はさせない」といった認可の制御をすることになる。普通は認可の判断してからメモを取りに行くはずが、逆。なんだか引っかかります。

**「このリソースに、この人はどう関わっているか」を、中身を取りに行く前に判断できないか。**

## TL;DR

- 「どのリソースに・誰が・どう関わるか」は role や scope では表せない。認可に使う**関係**、つまりオーナー・編集者・閲覧者といった結びつきを、リソースの中身とは別に持つ。これが **ReBAC** で、元は Google の Zanzibar、OSS 実装が OpenFGA。
- 関係だけで答えが出るので、中身を取りに行く前に判断できる。メモを引っこ抜かずに済む。
- AuthZEN で PDP に聞く、という形は保ったまま、判断の中身を OpenFGA の関係に委ねる（一覧は Search の口を足す）。ツール側のコードに認可は書き戻さない。

## 達成したいこと

メモ帳で、こういう共有をやりたい。

- alice が作ったメモは、alice のもの。作った人がオーナーで、読む・書く・消すが全部できる。
- alice は特定のメモを、相手を選んで共有できる。閲覧者として渡せば相手は読めるだけ、編集者なら書き換えもできる。
- 自分に共有されていない他人のメモは、無いのと同じ。一覧にも出ない。

<p align="center"><img src="images/relations.drawio.svg" alt="note:1 を中心に、左の alice から『オーナーとして書き込み』、右の bob から『閲覧だけ可能』の矢印が伸びる。上部には alice から bob への点線で『bob に「閲覧者」として共有する』。下の carol からは灰色の点線が赤い✕で止まり『関係なし』。alice はオーナー、bob は共有された閲覧者、carol は無関係で見えない。" width="606"></p>
<p align="center"><b><i>図1：alice がオーナーの note:1 を、bob に閲覧者として共有。carol は関係なしで、そのメモが見えない。できることは「メモとの関係」で決まる</i></b></p>

ツールに落とすと、こうなってほしい。

| そのメモとの関係 | read_note | write_note | delete_note |
|---|---|---|---|
| オーナー | ○ | ○ | ○ |
| 編集者 | ○ | ○ | × |
| 閲覧者 | ○ | × | × |
| 関係なし | × | × | × |

肝は、この縦軸が role ではなく「そのメモとの関係」なこと。alice は、あるメモのオーナーでも、別のメモでは閲覧者でもありうる。メモ1枚ごとに違います。

## RBAC / ABAC で愚直にやろうとすると

まず思いつくのは、前回使った RBAC か、属性で判断する ABAC です。でも、どちらもこの「リソース単位の共有」とは相性が悪い。

ロールでやろうとすると、ロールが爆発します。ロールは「その人が何者か」を表すもので、本来グローバルです。でも欲しいのは「このメモにどう関わるか」。無理にロールで表すと、`note:1 の閲覧者`・`note:1 の編集者`・`note:2 の閲覧者`…… と、リソースの数だけロールを作る羽目になる。メモが増えるほど掛け算で膨らんで、収拾がつきません。

<p align="center"><img src="images/rbac.drawio.svg" alt="RBAC のロール爆発の図。中央に点線で囲まれた『Role 一覧』の箱があり、中に『note:1 の閲覧者』『note:1 の編集者』『note:2 の閲覧者』『note:2 の編集者』『note:3 の閲覧者』『note:3 の編集者』と縦に積み上がり、下に続きを示す点。左の alice と右の bob から、それぞれ水平の矢印『持たされるロール』がこの一覧に向かう。赤字で『メモ × 関係 のぶんだけ、ロールが掛け算で増える』。" width="581"></p>
<p align="center"><b><i>図2：RBAC だと、リソースごとにロールが要る。メモが増えるほど掛け算で増えて、収拾がつかない</i></b></p>

属性とポリシーで判断する ABAC なら、ルール自体は書けます。「その人がメモのオーナーなら許可」「共有リストに入っていれば許可」。でも、そのルールを判定するには、メモのオーナーや共有リスト、つまりメモの属性が要る。その属性がメモ本体と一緒に入っているかぎり、結局メモを先に取ってこないと判断できず、さっきの「判断の前にメモを取得」に逆戻りです。

<p align="center"><img src="images/abac.drawio.svg" alt="ABAC で判断の前にメモを取得してしまうシーケンス図。参加者は alice・アプリ（PEP）・DB（メモ）。① alice がアプリに write_note(note:1) を投げる。② アプリは判断のため、まずメモを取得（赤矢印）で DB を引く。③ メモ owner=alice・共有=[bob] が返る。④ owner なら許可、で判断。⑤ 結果を返す（青）。アプリの吹き出しは関西弁で『判断の前やのに、もうメモ取ってもうた…』。赤字で『判断の前に、もうメモを取っている。取る前に聞く、が崩れる。』。" width="581"></p>
<p align="center"><b><i>図3：ABAC だと、ポリシーを判定するために先にメモを取る。判断の前に取得＝取る前に聞く、が崩れる</i></b></p>

欲しいのは、メモ本体を取らずに「この人は note:1 の閲覧者か？」だけを、別の場所に聞いて答えられる仕組み。それが次に見る ReBAC です。

## ReBAC：関係を別の場所に持つ

参考：[Google Zanzibar](https://research.google/pubs/pub48190/)、[OpenFGA](https://openfga.dev/)

ReBAC の答えは素直で、**関係そのものを事実として、メモの中身とは別の場所に持つ**。

書き方はこれだけです。

```
note:1  owner   alice
note:1  viewer  bob
```

これを「タプル」と呼びます。`オブジェクト # 関係 @ ユーザー` の形で、`note:1#owner@alice`・`note:1#viewer@bob`。関係1つが1行です。

判定は、この事実に聞くだけ。「bob は note:1 の viewer か？」と問い合わせて、行があれば yes。メモの中身は一切見ません。だから中身を取りに行く前に答えが出る。さっき崩れた「取る前に聞く」が、ここで戻ります。

<p align="center"><img src="images/rebac-seq.drawio.svg" alt="ReBAC のシーケンス図。参加者は alice・アプリ（PEP）・関係ストア・メモ（DB）。関係ストアの上には紙で『関係ストアが持つタプル：note:1 # owner @ alice、note:1 # viewer @ bob』が添えられ、点線『これを見て判断』でつながる。① alice がアプリに write_note(note:1) を投げる。② アプリは関係ストアに『note:1 を write していい？』と聞き、③ yes（owner=alice）が返る。ここで『― ここまでメモに触れていない ―』の注記。④ 許可してから、ここで初めてメモ（DB）を取得する。⑤ メモが返る。⑥ 結果を返す（青）。アプリの吹き出しは関西弁で『メモ触らんでも、関係だけで分かるわ』。下に『判断は関係ストアで済み、メモに触るのは許可の後。取る前に聞く、が成立。』。図3（ABAC）と逆で、判断の前にメモを取らない。" width="598"></p>
<p align="center"><b><i>図4：ReBAC なら、判断は関係ストアに聞くだけ。メモに触るのは許可が出た後。図3 と逆で「取る前に聞く」が成立する</i></b></p>

この "関係を別に持って、関係だけで判断する" が、Google の Zanzibar が広めた発想で、その OSS 実装が OpenFGA です。

### 関係は、つなげられる

関係は、人とモノの直結だけではありません。関係どうしを**つなげられます**。

```
team:eng の member   ← alice
note:1   の viewer    ← team:eng の member 全員
note:1   の viewer    ← bob
```

さっきと同じ `オブジェクト # 関係 @ ユーザー` の形で書くと、こうです。

```
team:eng#member@alice
note:1#viewer@team:eng#member
note:1#viewer@bob
```

2行目の宛先 `team:eng#member` は「team:eng の member 全員」を指します。ユーザー1人ではなく、関係の集合を宛先にできる。これが“たどれる”理由です。

bob は `note:1#viewer@bob` を直接持つので、そのまま viewer。一方 alice には note:1 への直接のタプルがありません。でも「alice は team:eng の member」「team:eng の member は note:1 の viewer」を**たどれば**、alice も note:1 を読める。

<p align="center"><img src="images/group.drawio.svg" alt="関係をたどる図。alice から team:eng（グループ）へ『member』、team:eng から note:1（メモ）へ『viewer』の矢印。上に赤い点線で alice から note:1 へ『たどると、alice も viewer』。一方 bob は下から note:1 へ『直接 viewer』の矢印を直接持つ。alice は team を経由してたどって viewer、bob は直接 viewer、という対比。" width="564"></p>
<p align="center"><b><i>図5：alice は team:eng をたどって note:1 の viewer、bob は直接 viewer。直接のタプルが無くても、たどれば読める</i></b></p>

これが ReBAC の強みです。Google Drive の「チームに共有」や「フォルダを共有すると中のファイルも見える」が、関係をたどるだけで出る。ロールのように札を配り直す必要も、毎回属性を集め直す必要もありません。

### どの状況で光るか

ReBAC は銀の弾丸ではありません。認可が「何で決まるか」で、光る道具は変わります。

| 方式 | 決め手 | 向いている状況 | 別の方式が要る状況 |
|---|---|---|---|
| RBAC | その人の役割 | 「誰が何をできるか」が職務で決まり、リソースを区別しなくてよい | リソース1つごとに権限が違う |
| ReBAC | その人とリソースの関係 | 共有・所有・階層のように、リソースごとに権限が違う | リクエストごとの値・属性で決まる（時刻・金額・場所など） |
| ABAC | 人・リソース・状況の属性と、その条件式 | 「営業部が、平日の業務時間に、社内から」のような条件の掛け合わせ | 「誰が何を見られるか」を一覧したい |

RBAC が向くのは、「管理画面に入れるのは管理者だけ」のように、その人が何者かだけで決まるときです。前回の `reader`／`writer`／`admin` がまさにこれでした。「どのメモか」を区別し始めた途端に、図2のロール爆発が起きます。

ReBAC が向くのは、Google Drive の共有のように、リソースごとに「誰がどう関わるか」が違うときです。関係をたどれるのも強みで、「alice はチーム A の一員、チーム A はフォルダ X の編集者、だから alice は X の中のファイルを編集できる」と導けます。逆に「業務時間内だけ」のような条件は、関係の事実としては持てません。

ABAC は表現力がいちばん高く、時刻・金額・部署のような条件を自由に組み合わせられます。その代わり、判定のたびに属性を集めてくる必要がある。リソースの属性が要るなら、図3のように先にリソースを取ることになります。

どれか1つが勝つ、ではありません。大枠は RBAC、リソースごとの共有は ReBAC、時刻や金額の条件は ABAC、と混ぜるのが普通です。今日やるのは、その中の「関係で決まる」ところを ReBAC に任せる、という一手です。

## OpenFGA：ReBAC を提供する OSS

参考：[OpenFGA](https://openfga.dev/)

OpenFGA は、さっきの Zanzibar の考え方を OSS で実装したものです（CNCF プロジェクト）。やることは一貫していて、関係のタプルを持ち、「この人はこのリソースにこう関われるか」を**関係だけで**答える。

まず、型と関係を宣言します。関係の宣言（authorization model）です。

```
type user
type team
  relations
    define member: [user]
type note
  relations
    define owner:  [user]
    define editor: [user] or owner
    define viewer: [user, team#member] or editor
```

`or editor` が継承（編集者は閲覧者でもある）、`team#member` が group（チームのメンバー全員）です。

あとは、HTTP で、おもに3つの操作をやりとりします。

- Write：タプルを入れる。`note:1#owner@alice`、`team:eng#member@alice` など。
- Check：「alice は note:1 の editor か？」→ true / false。関係をたどって答える点チェック。
- ListObjects：「alice が viewer のオブジェクトはどれ？」→ `[note:1, note:3]`。逆引きで一覧を返す。

この Check と ListObjects を、前回の口につなぎます。[Day 15](https://qiita.com/kou1046/items/057f506ac2f959e09589) では、MCP（PEP）と PDP の問い合わせを **AuthZEN** という標準で話すようにしました。「この操作していい？」を投げて `decision` をもらう **Evaluation** の口です。今日はもう一つ、「このユーザーが使えるリソースは？」を聞く **Resource Search** の口も使う。

この2つが、OpenFGA にそのまま対応します。Evaluation（点チェック）は **Check**、Resource Search（一覧）は **ListObjects**。だから自作 PDP は、受けた AuthZEN リクエストを OpenFGA の Check / ListObjects に流すだけで済みます。

## 作ってみる

### 作るもの

仕様：[OpenID AuthZEN「Authorization API 1.0」](https://openid.net/specs/authorization-api-1_0.html) の Search API（Section 8）

[Day 15](https://qiita.com/kou1046/items/057f506ac2f959e09589) の自作 PDP はそのまま玄関に置き、その裏に **OpenFGA** を足します。関係（owner / viewer / editor、team のメンバーシップ）は OpenFGA のタプルに持たせ、判断を OpenFGA に委ねます。前回の role 判定（`reader` / `writer` / `admin`）は今回は使わず、認可は関係だけで決めます。

使う口は AuthZEN の2つ。

- 点チェック（Evaluation、前回と同じ口）：`write_note` / `delete_note` / `read_note`（id あり）は「alice は note:1 を write していい？」。PDP は OpenFGA に Check を投げる。
- 一覧（Resource Search、今日の新しい口）：`read_note`（id なし）は「alice が読めるノートはどれ？」。PDP は OpenFGA に ListObjects を投げる。

登場人物：

- MCP サーバー（PEP）：点チェックは前回の口のまま。一覧だけ Search の口に替える。
- 自作 PDP：`/access/v1/evaluation` と `/access/v1/search/resource` を実装。中身は OpenFGA への Check / ListObjects。今回は AuthZEN を喋る OpenFGA の薄い proxy。
- OpenFGA：関係のタプルを持つ。`note:1#owner@alice`、`note:1#viewer@team:eng#member` など。
- Keycloak：ログイン（前回のまま）。Postgres：メモ本体の保管（[Day 7](https://qiita.com/kou1046/items/15c81d7decf9dddd874e) と同じ。ただし owner 絞りは OpenFGA に移す）。

判定は OpenFGA ですが、関係の**タプルを書く**のはアプリの仕事です。`write_note` で新しいメモを作ったら owner のタプルを1つ Write し、共有は `share_note`（相手と権限を指定）で viewer / editor のタプルを足す。だから「メモ本体（Postgres）」と「関係（OpenFGA）」の両方を、作成・共有のたびに揃えて書くことになります。

<p align="center"><img src="images/build-seq.drawio.svg" alt="Day 16 のシーケンス図。参加者は alice・MCP サーバー（PEP）・自作 PDP・OpenFGA。上段『点チェック：write_note』では、① alice が write_note を呼び、② MCP が自作 PDP に evaluation『can_write note:1?』を聞き、③ 自作 PDP が OpenFGA に Check(alice, editor, note:1) を投げ、④ yes、⑤ decision: true が返り、⑥ 許可の後に Postgres へ書き込み、⑦ 結果を返す。下段『一覧：read_note（id なし）』では、⑧ read_note()、⑨ MCP が自作 PDP に search『alice が read できる note は？』、⑩ OpenFGA に ListObjects(alice, viewer, note)、⑪ [note:1, note:3]、⑫ 読めるメモの id、⑬ その id のメモを Postgres から取得、⑭ 一覧を返す。点チェックは Evaluation→Check、一覧は Search→ListObjects、どちらも OpenFGA が裏で判断する。" width="630"></p>
<p align="center"><b><i>図6：点チェック（write_note）は Evaluation→OpenFGA Check、一覧（read_note）は Search→OpenFGA ListObjects。前回の PDP の裏に OpenFGA を置き、どちらの口も関係で判断する</i></b></p>

## 感想

いちばん腑に落ちたのは、RBAC / ReBAC / ABAC は「この条件だからこれ」と最初に選ぶものじゃない、ということでした。要件が積み上がって、気づけばその形になっている。「このメモだけ共有」が入れば自然に“関係”＝ReBAC が要るし、「これがあるとダメ」の条件を足せば自然に“条件”＝ABAC が要る。選ぶというより、足した要件がどの方式の話かに気づくだけ。

とはいえ、引き出しとして知っておくのは大事です。ReBAC という選択肢を知らないと、関係の問題を RBAC か ABAC に無理やり押し込むことになる。まさに今日見た、ロールが爆発する（図2）か、判断の前にメモを取る（図3）か、のどちらかに。今日ひとつ、引き出しが増えました。

だから、どれか1つで戦うのではなく、要件に合わせて混ざっていく。今日の「自作 PDP の裏に OpenFGA を足す」も、その混ざり方の一手でした。

それと、OpenFGA に寄せても、全部は寄りきりませんでした。「共有は3件まで」のような集計、外部サービスへの問い合わせ、本文の中身で決める判断。こういう“関係に落ちない”ものは OpenFGA では書けません。今回の PDP は薄い proxy のままですが、そういう判断が出てきたら、玄関の Go に書き足せる余地が残っている。関係は OpenFGA、落ちないものは Go。ここでも、混ざる。

逆に、地味に効いたのは二重管理でした。メモ本体は Postgres、関係は OpenFGA。別々に持つから「取る前に聞く」が成り立つ一方で、メモを作るたび・共有するたびに、両方へ書いて揃える手間がついて回る。きれいに分けた代償が、ここに出ます。
