---
title: RBAC でも ABAC でも解決しづらいリソース共有を、OpenFGA の ReBAC で実現する
tags: MCP ReBAC OpenFGA Zanzibar Authorization
---

## 今日の問い

とあるユーザーが、リソースを他のユーザーに共有するようなアプリの認可は、複雑なものになりがちです。

たとえば Google Drive。あるファイルは閲覧者、別のは編集者、また別のはそもそも見えない。「このファイルに、あなたがどう紐づいているか」で決まります。

そのファイルに対して「閲覧だけできる人」なのか「編集もできる人」なのか、誰がどう関われるかの情報が、ファイルごとに必要になるでしょう。

メモ帳アプリで考えると、ここで素朴なやり方は詰まります。「このメモは誰のもので、誰に共有されているか」を知るには、メモの情報を先に引っこ抜くしかありません。

つまり、一度メモをとってきて、「このメモは...キミは閲覧者だから編集はさせない」といった認可の制御をすることになる。普通は認可の判断をしてからメモを取りに行くはずが、順序が逆になります。なんか引っかかりますよね。

**「このリソースに、この人はどう関わっているか」を、中身を取りに行く前に判断できないか。**

## TL;DR

- リソースのオーナー・編集者・閲覧者という関係をリソースと別に専用のストアに持つのが ReBAC。元は Google の Zanzibar、OSS 実装が OpenFGA。
- その専用のストアに問い合わせると関係の答えが出るので、リソースの中身を取りに行く前に判断できる。
- 認可の判断はアプリのコードに書かず、関係ストアに聞くだけ。共有の付け外しもユーザー本人が実行時にできる。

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

ロールでやろうとすると、ロールが爆発します。ロールは「その人が何者か」を表すもので、本来グローバルです。

欲しいのは「このメモにどう関わるか」。無理にロールで表すと、`note:1 の閲覧者`・`note:1 の編集者`・`note:2 の閲覧者`…… と、リソースの数だけロールを作る羽目になる。メモが増えるほど掛け算で膨らんで、収拾がつきません。

<p align="center"><img src="images/rbac.drawio.svg" alt="RBAC のロール爆発の図。中央に点線で囲まれた『Role 一覧』の箱があり、中に『note:1 の閲覧者』『note:1 の編集者』『note:2 の閲覧者』『note:2 の編集者』『note:3 の閲覧者』『note:3 の編集者』と縦に積み上がり、下に続きを示す点。左の alice と右の bob から、それぞれ水平の矢印『持たされるロール』がこの一覧に向かう。赤字で『メモ × 関係 のぶんだけ、ロールが掛け算で増える』。" width="581"></p>
<p align="center"><b><i>図2：RBAC だと、リソースごとにロールが要る。メモが増えるほど掛け算で増えて、収拾がつかない</i></b></p>

属性とポリシーで判断する ABAC なら、ルール自体は書けます。「その人がメモのオーナーなら許可」「共有リストに入っていれば許可」とかですね。

でも、そのルールを判定するには、メモのオーナーや共有リスト、つまりメモの属性が要る。その属性がメモ本体と一緒に入っているかぎり、メモを先に取ってこないと判断できません。

認可制御の前にメモをとってくる操作は、何か違和感があります。

<p align="center"><img src="images/abac.drawio.svg" alt="ABAC で判断の前にメモを取得してしまうシーケンス図。参加者は alice・アプリ（PEP）・DB（メモ）。① alice がアプリに write_note(note:1) を投げる。② アプリは判断のため、まずメモを取得（赤矢印）で DB を引く。③ メモ owner=alice・共有=[bob] が返る。④ owner なら許可、で判断。⑤ 結果を返す（青）。アプリの吹き出しは関西弁で『判断の前やのに、もうメモ取ってもうた…』。赤字で『判断の前に、もうメモを取っている。取る前に聞く、が崩れる。』。" width="581"></p>
<p align="center"><b><i>図3：ABAC だと、ポリシーを判定するために先にメモを取る。判断の前に取得＝取る前に聞く、が崩れる</i></b></p>


メモ本体を取得せず、「取得者とメモの関係データ」だけを、別の場所に聞いて答えられる仕組みがあればよさそうです。それが次に見る ReBAC です。

## ReBAC：関係を別の場所に持つ

参考：[Google Zanzibar](https://research.google/pubs/pub48190/)、[OpenFGA](https://openfga.dev/)

ReBAC の答えは素直で、**関係そのものを事実として、メモの中身とは別の場所に持つ**。

「関係」を表す設定の書き方はこれだけです。

```
note:1  owner   alice
note:1  viewer  bob
```

これを「タプル」と呼びます。`オブジェクト # 関係 @ ユーザー` の形で、`note:1#owner@alice`・`note:1#viewer@bob`。関係1つが1行です。

認可の判定は、この事実に聞くだけ。「bob は note:1 の viewer か？」と問い合わせて、行があれば yes。メモの中身は一切見ません。だから中身を取りに行く前に deny / allow が判断できるようになるということですね。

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

2行目の宛先 `team:eng#member` は「team:eng の member 全員」を指します。ユーザー1人ではなく、関係の集合を宛先にできる。入れ子にできるわけですね。

bob は `note:1#viewer@bob` を直接持つので、そのまま viewer。一方 alice には note:1 への直接のタプルがありません。でも「alice は team:eng の member」「team:eng の member は note:1 の viewer」をたどれば、alice も note:1 を読める。

<p align="center"><img src="images/group.drawio.svg" alt="関係をたどる図。alice から team:eng（グループ）へ『member』、team:eng から note:1（メモ）へ『viewer』の矢印。上に赤い点線で alice から note:1 へ『たどると、alice も viewer』。一方 bob は下から note:1 へ『直接 viewer』の矢印を直接持つ。alice は team を経由してたどって viewer、bob は直接 viewer、という対比。" width="564"></p>
<p align="center"><b><i>図5：alice は team:eng をたどって note:1 の viewer、bob は直接 viewer。直接のタプルが無くても、たどれば読める</i></b></p>

これが ReBAC の強みです。Google Drive の「チームに共有」や「フォルダを共有すると中のファイルも見える」が、関係をたどるだけで出る。ロールのように札を配り直す必要も、毎回属性を集め直す必要もありません。

## OpenFGA：ReBAC を提供する OSS

参考：[OpenFGA](https://openfga.dev/)

OpenFGA は、さっきの Zanzibar の考え方を OSS で実装したものです。

やることは一貫していて、関係のタプルを持ち、「この人はこのリソースにこう関われるか」を関係だけで答える。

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

この Check と ListObjects を、前回の口につなぎます。[Day 15](https://qiita.com/kou1046/items/057f506ac2f959e09589) では、MCP（PEP）と PDP の問い合わせを **AuthZEN** という標準で話すようにしました。

「この操作していい？」を投げて `decision` をもらう Evaluation API の口です。今日はもう一つ、「このユーザーが使えるリソースは？」を聞く Resource Search API の口も使う。

この2つが、OpenFGA にそのまま対応します。Evaluation API は Check、Resource Search（一覧）は ListObjects。

今回の自作 PDP は、PEP から受けた AuthZEN リクエストを OpenFGA の Check / ListObjects に流すような proxy になります。

## 作ってみる

### 作るもの

仕様：[OpenID AuthZEN「Authorization API 1.0」](https://openid.net/specs/authorization-api-1_0.html) の Search API

[Day 15](https://qiita.com/kou1046/items/057f506ac2f959e09589) の自作 PDP はそのまま玄関に置き、その裏に **OpenFGA** を足します。関係（owner / viewer / editor、team のメンバーシップ）は OpenFGA のタプルに持たせ、判断を OpenFGA に委ねます。前回の role 判定（`reader` / `writer` / `admin`）は今回は使わず、認可は関係だけで決めます。

使う口は AuthZEN の2つ。

- Evaluation（前回と同じ口）：`write_note` / `delete_note` / `read_note` の各ツールについて、実行ユーザーに権限があるか確認。PDP は OpenFGA に Check を投げる。
- Resource Search（今日の新しい口）：`read_note` のツールについて、実行ユーザーが読めるノートの一覧を返す。PDP は OpenFGA に ListObjects を投げる。

登場人物は以下。

- MCP サーバー（PEP）：Evaluation は前回の口のまま。一覧だけ Search の口に替える。
- 自作 PDP：`/access/v1/evaluation` と `/access/v1/search/resource` を実装。中身は OpenFGA への Check / ListObjects。今回は AuthZEN を喋る OpenFGA の薄い proxy。
- OpenFGA：関係のタプルを持つ。`note:1#owner@alice`、`note:1#viewer@team:eng#member` など。
- Keycloak：ログイン（前回のまま）。
- Postgres：メモ本体の保管（[Day 7](https://qiita.com/kou1046/items/15c81d7decf9dddd874e) と同じ。ただし owner 絞りは OpenFGA に移す）。

OpenFGA の `user:<名前>` には、今回はログを読みやすくするため Keycloak のユーザー名（`preferred_username`）を使います。[Day 7](https://qiita.com/kou1046/items/15c81d7decf9dddd874e) の「持ち主は iss＋sub の組」ほど厳密ではありません。team のメンバーシップは model には入れてありますが（図5 の group の説明用）、今回の実験では使いません。

判定は OpenFGA ですが、関係のタプルを書くのもアプリの仕事です。

`write_note` で新しいメモを作ったら owner のタプルを1つ Write し、共有は `share_note`（相手と権限を指定）で viewer / editor のタプルを足す。共有できるのはオーナーだけです。

「メモ本体（Postgres）」と「関係（OpenFGA）」を、作る・共有する・消すのたびに両方更新することに注意です。

<p align="center"><img src="images/build-seq.drawio.svg" alt="Day 16 のシーケンス図。参加者は alice・MCP サーバー（PEP）・自作 PDP・OpenFGA。上段『点チェック：write_note』では、① alice が write_note を呼び、② MCP が自作 PDP に evaluation『can_write note:1?』を聞き、③ 自作 PDP が OpenFGA に Check(alice, editor, note:1) を投げ、④ yes、⑤ decision: true が返り、⑥ 許可の後に Postgres へ書き込み、⑦ 結果を返す。下段『一覧：read_note（id なし）』では、⑧ read_note()、⑨ MCP が自作 PDP に search『alice が read できる note は？』、⑩ OpenFGA に ListObjects(alice, viewer, note)、⑪ [note:1, note:3]、⑫ 読めるメモの id、⑬ その id のメモを Postgres から取得、⑭ 一覧を返す。点チェックは Evaluation→Check、一覧は Search→ListObjects、どちらも OpenFGA が裏で判断する。" width="630"></p>
<p align="center"><b><i>図6：点チェック（write_note）は Evaluation→OpenFGA Check、一覧（read_note）は Search→OpenFGA ListObjects。前回の PDP の裏に OpenFGA を置き、どちらの口も関係で判断する</i></b></p>

### 実際に作ったもの

- https://github.com/kou1046/advent2026-mcp-authz/tree/main/days/12-16-rebac-openfga

前提

- Docker、make、jq、openssl、Go

すべて手元（`127.0.0.1`）だけで完結します。OpenFGA は memory で動かすので、`make down` で関係も消えます。

```sh
make up    # OpenFGA・Postgres・Keycloak・PDP・MCP(PEP) を立ち上げる（alice / bob / carol を用意）
           # store と authorization model（さっきの DSL）は MCP が起動時に OpenFGA へ入れる
make exp   # alice が作って bob に共有。関係で許可／拒否が決まるのを見る
make logs  # MCP → PDP → OpenFGA の流れをログで見る
make down  # 片づけ
```

### 試してみる：alice が作って、bob に共有する

`make exp` のシナリオはこうです。alice が2枚メモを作り、片方だけ bob に渡す。carol には何も渡さない。

<p align="center"><img src="images/usecase.drawio.svg" alt="試してみる のユースケース図。alice（左）が note:n1 と note:n2 を作り、両方に『owner（作った人）』の矢印が伸びる。alice から bob（右上）へ上を通る点線で『note:n1 を viewer で共有』。bob から note:n1 へ『viewer（共有された）／読めるが書けない』の矢印。carol（右下）から note:n2 への線は赤い✕で止まり『どのメモとも関係なし』。下に『見れる note の一覧：alice=[n1,n2]／bob=[n1]／carol=[]』。" width="563"></p>
<p align="center"><b><i>図7：alice が n1 と n2 を作り、n1 だけを bob に viewer で共有する。bob は n1 を読めるが書けない、carol はどのメモとも関係がなく一覧にも出ない</i></b></p>

```text
$ make exp
=== alice：メモを2枚作る（作った人がオーナー） ===
  write_note 買い物    → ✓ 許可  # note=n1
  write_note 日記      → ✓ 許可  # note=n2

=== alice：note=n1 を bob に viewer として共有 ===
  share_note n1 to=bob as=viewer → ✓ 許可

=== bob：共有されたものだけ見える ===
  read_note（一覧）  → ✓ 許可  # 読める=[n1]（n2 は出ない）
  read_note n1       → ✓ 許可  # viewer なので読める
  write_note n1      → ✗ 拒否  # viewer は書けない
  read_note n2       → ✗ 拒否  # 関係なし

=== carol：何も共有されていない ===
  read_note（一覧）  → ✓ 許可  # 読める=[]
  read_note n1       → ✗ 拒否  # 関係なし
```

狙いどおりです。bob の一覧に n2 は出ないし、viewer のままでは書けない。carol は一覧が空っぽで、n1 を名指しで読もうとしても弾かれます。「関係が無い人には、無いのと同じ」が出ています。

alice が作ったとき・共有したときに、OpenFGA にはこのタプルが書かれています。

```text
note:n1 # owner  @ alice    ← write_note（作成）で書いた
note:n1 # viewer @ bob      ← share_note で書いた
```

判定は、このタプルに聞くだけ。たとえば bob の一覧では、MCP は PDP の Resource Search を叩きます。

<p align="center"><img src="images/comm-mcp-pdp.drawio.svg" alt="MCP（PEP）が自作 PDP に request を送る（1対1）。" width="350"></p>

```text
# MCP（PEP）→ PDP に投げた search request（AuthZEN）
POST http://pdp:9200/access/v1/search/resource
{
  "subject":  { "type": "user", "id": "bob" },
  "action":   { "name": "can_read" },
  "resource": { "type": "note" }
}

# PDP → MCP の response（読めるメモの一覧）
{ "results": [ { "type": "note", "id": "n1" } ] }
```

PDP はこれを、そのまま OpenFGA の ListObjects に流しただけ。`can_read` は OpenFGA の relation `viewer` に写します。

<p align="center"><img src="images/comm-pdp-fga.drawio.svg" alt="自作 PDP と OpenFGA の1対1。request は PDP→OpenFGA、response は PDP←OpenFGA。" width="350"></p>

```text
# PDP → OpenFGA：ListObjects（逆引き）
POST http://openfga:8080/stores/{store}/list-objects
{
  "authorization_model_id": "{model}",
  "user":     "user:bob",
  "relation": "viewer",
  "type":     "note"
}

# OpenFGA → PDP の response
{ "objects": ["note:n1"] }
```

`{store}` と `{model}`（authorization_model_id）は、起動時に OpenFGA が振る id です。

MCP は「bob が読めるのは n1」を受け取ってから、その id のメモ本体だけを Postgres に取りに行きます。一覧を作るのに、メモを全部引っこ抜いて中身で絞ったりしません。

Evaluation も同じ。bob が `write_note n1`（書き換え）を叩くと、MCP は PDP にこう聞いて、

<p align="center"><img src="images/comm-mcp-pdp.drawio.svg" alt="MCP（PEP）が自作 PDP に request を送る（1対1）。" width="350"></p>

```text
POST http://pdp:9200/access/v1/evaluation
{
  "subject":  { "type": "user", "id": "bob" },
  "action":   { "name": "can_write" },
  "resource": { "type": "note", "id": "n1" }
}
```

PDP は `can_write` を relation `editor` に写して、OpenFGA に Check を投げます。

<p align="center"><img src="images/comm-pdp-fga.drawio.svg" alt="自作 PDP と OpenFGA の1対1。request は PDP→OpenFGA、response は PDP←OpenFGA。" width="350"></p>

```text
# PDP → OpenFGA：Check（点チェック）
POST http://openfga:8080/stores/{store}/check
{
  "authorization_model_id": "{model}",
  "tuple_key": { "user": "user:bob", "relation": "editor", "object": "note:n1" }
}

# OpenFGA → PDP の response
{ "allowed": false }
```

bob は viewer どまりで editor ではないので、`allowed: false`。PDP はこれを `{"decision": false}` にして PEP に返し、write は弾かれます。

### 関係を1つ足すと、判断が変わる（コードは無改修）

前回は、ポリシー（YAML）に rule を1行足すと判断が変わりました。今回はそれが**タプル1つ**になります。

alice が bob を editor に昇格する。`share_note n1 to=bob as=editor` で、タプルを1つ足すだけ。

<p align="center"><img src="images/promote.drawio.svg" alt="editor 昇格のユースケース図。alice が吹き出しで『bob にも編集させてやるか』と言い、OpenFGA へ点線の矢印『share_note n1 to=bob as=editor』でタプルを1本足す。タプルを足すのは alice。" width="485"></p>
<p align="center"><b><i>図8：editor への昇格は、alice が share_note で OpenFGA にタプル（note:n1 # editor @ bob）を1本足すこと。これで bob の write_note が通る</i></b></p>

```text
note:n1 # editor @ bob      ← 足されるのはこれ
```

そのうえで、同じ `make exp` の続きで、bob がさっきと同じ `write_note n1` を叩くと、

```text
=== alice：bob を editor に昇格 ===
  share_note n1 to=bob as=editor → ✓ 許可
  （bob 再び）write_note n1       → ✓ 許可  # editor になったので書ける
```

通りました。PEP→PDP も PDP→OpenFGA も、request は1バイトも変わっていません。変わったのは、OpenFGA に editor タプルが1つ増えたこと。同じ Check の答えが反転します。

<p align="center"><img src="images/comm-pdp-fga.drawio.svg" alt="自作 PDP と OpenFGA の1対1。request は PDP→OpenFGA、response は PDP←OpenFGA。" width="350"></p>

```text
# PDP → OpenFGA：Check（さっきと同じ request）
POST http://openfga:8080/stores/{store}/check
{
  "authorization_model_id": "{model}",
  "tuple_key": { "user": "user:bob", "relation": "editor", "object": "note:n1" }
}

# OpenFGA → PDP の response（editor タプルを足したので）
{ "allowed": true }
```

前回は YAML の rule、今回は関係のタプル。

しかも前回は開発者がデプロイして足すものでしたが、今回はエンドユーザー（alice 本人）が `share_note` で実行時に足します。開発者もデプロイも要りません。

最後に、delete はオーナーだけ。

```text
=== 片付け：delete はオーナーだけ ===
  （bob）delete_note n1    → ✗ 拒否  # owner じゃない
  （alice）delete_note n2  → ✓ 許可  # owner なので消せる
```

bob は editor になっても、オーナーではないので消せない。関係ごとにできることが分かれているのが、そのまま出ています。

## 感想

ReBAC を実装しててめんどそうだなと思ったのは、メモ本体は DB、関係は OpenFGA、と同時に保存する必要があることです。

別々のストアに書くうえに、どちらのストアのデータ欠落も許されないため、分散トランザクションと似たような問題がありそうですね。きちんとやるなら outbox、つまり DB の同じトランザクションで「あとで OpenFGA に反映する」という行も一緒に書いておき、別のプロセスがそれを拾って反映する方式、を使うことになりそう。

もう一つ。判定は PDP 経由なのに、タプルを書くのは MCP が OpenFGA を直接叩いています。AuthZEN が標準化したのは判定（Evaluation / Search）だけで、書き込みは範囲外。だから OpenFGA の独自 API を直で叩くしかなく、MCP に「OpenFGA にも書く」という関心が入ってしまいます。

<p align="center"><img src="images/bypass.drawio.svg" alt="素朴版の図。点線の『アプリ』枠に Postgres と MCP（PEP）、点線の『認可基盤』枠に 自作 PDP と OpenFGA。MCP → Postgres『メモ書き込み』。MCP →『判定（AuthZEN）』→ 自作 PDP →『Check / ListObjects』→ OpenFGA。MCP から太い矢印が PDP を迂回して OpenFGA へ『タプル書き込み＝PDP 迂回』。" width="474"></p>
<p align="center"><b><i>図9：素朴版。MCP が Postgres（メモ）と OpenFGA（タプル）の両方に書く。タプルは PDP を迂回して直叩き</i></b></p>

さっき名前だけ出した outbox を使うと、MCP は Postgres に「メモ＋outbox」を書くだけで済み、OpenFGA への反映は worker に移せます。ある程度 MCP は OpenFGA を意識しなくて済みます。

<p align="center"><img src="images/outbox.drawio.svg" alt="outbox 版の図。点線の『アプリ』枠（L 字）に Postgres・MCP（PEP）・worker、点線の『認可基盤』枠に 自作 PDP と OpenFGA。MCP → Postgres『メモ＆outbox 書き込み』。MCP →『判定（AuthZEN）』→ 自作 PDP →『Check / ListObjects』→ OpenFGA。worker は Postgres から『outbox 読み込み』、OpenFGA へ『タプル書き込み』。MCP は OpenFGA を直接叩かず、worker はアプリ側にいる。" width="475"></p>
<p align="center"><b><i>図10：outbox 版。MCP は Postgres に「メモ＋outbox」を書くだけ。worker が outbox を受けて OpenFGA にタプルを書き込む</i></b></p>

とはいえ、worker はアプリ側だし、outbox 行も結局 MCP 側で書く。「OpenFGA に反映する」という関心は、形を変えて残り続けます。読み（判定）は AuthZEN で標準化されて PDP に預けられたのに、書き（管理）はこうして各ストアの都合として手元に残る。この辺の関心分離、難しいな〜、というのが正直な感想です。

## 次回

今回やったのは「このノートに、この人がどう関わっているか」という**関係**での判定でした。owner / viewer / editor は、保存された事実で、リクエストの時刻や中身では変わりません。でも「平日の日中だけ共有を有効にする」のような、**リクエストごとに変わる条件**は、関係としては持てません。

次回は、その条件を足す **ABAC** を見ます。関係（ReBAC）の上に「時刻・金額といった属性＋条件式」を重ねる方向で、OpenFGA の Conditions で今回のラボに増築してみます。これで RBAC → ReBAC → ABAC が一通りそろいます。
