---
title: 一番セキュアらしい静的登録、サボると認可コードが漏れた
tags: MCP OAuth Keycloak Claude Security
---

## 今日の問い

[Day 3](https://qiita.com/kou1046/items/dcdedf12db7a88f255a7) で、claude.ai のカスタムコネクターの「OAuth クライアント」の3択を試しました。DCR を選んでも CIMD で来たり、その逆だったり。

ここまで、実際に MCP を作ってきましたが、ずっと DCR に任せてました。claude.ai が繋ぐたびに、自分で認可サーバーにクライアントを登録してくれる方式です。楽ですが、[Day 6](https://qiita.com/kou1046/items/a9ac5eca52b1d9671959) で見たとおり、再接続のたびにクライアントが1つずつ増えていきます。

では、残った1つ、「独自の OAuth クライアント」（静的登録）を使うとどうなるか。提供者が認可サーバーにクライアントを手で1つ作って、その ID を claude.ai に入れる。登録方式の中では、静的登録が一番単純で、一番セキュアに見えます。ただ、手で作るぶん、めんどうではあります。

**一番セキュアらしい静的登録。でも、その手間を提供者がサボったら、どうなるでしょうか。**

## TL;DR

- 静的登録なら、クライアントは提供者が作った1つだけ。繋ぎ直しても増えず、DCR の登録窓口も閉じられる。
- つらいのは MCP 提供者の手作業。claude.ai がまとめて要求するスコープまで、手で付ける羽目になる。テナントやクライアントが増えれば、掛け算で積み上がる。
- その手間をケチって `redirect_uri` をワイルドカードにすると、穴を開けるのは提供者なのに、認可コードが漏れる。

## 静的登録とは

仕様：[RFC 6749 §2](https://www.rfc-editor.org/rfc/rfc6749#section-2)、[MCP 仕様（2026-07-28）Client Registration](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization/client-registration)

OAuth では、クライアントは使う前に、認可サーバーに登録しておく決まりです。ただ、どう登録するかは仕様の範囲外で、管理画面から手で作る、くらいが想定されています。今日の静的登録は、この素朴なやり方です。

<p align="center"><img src="images/static-registration.drawio.svg" alt="静的登録の流れ。上段は提供者の枠で、提供者、MCP サーバー、認可サーバー（Keycloak）が並ぶ。MCP サーバーと認可サーバーは同じ人が持つ。① 提供者が認可サーバーに手で登録して、client_id をもらう。② 提供者が「claude.ai から繋ぐなら、この client_id 使ってや」と、client_id = claude-ai をアナウンスする（公開してよい。秘密ではない）。③ claude.ai を使う alice・bob・carol の3人が、それぞれ claude.ai のカスタムコネクター設定の「独自の OAuth クライアントを使用する」の「OAuth クライアント ID」欄（赤枠）に入れる。④ claude.ai は、ログインのとき、この client_id を名乗って認可サーバーへ来る" width="720"></p>
<p align="center"><sub><b><i>図1：静的登録。提供者が client_id を1つ作ってアナウンスし、claude.ai を使う人たちが各自のコネクターに入れる</i></b></sub></p>

入れる先は、claude.ai のカスタムコネクターの「独自の OAuth クライアントを使用する」です。注目したいのは、欄の下の説明です。

client_id は

> 公開識別子です。API キーやトークンではありません。

シークレットは

> 認可サーバーが必要とする場合を除き、空白のままに。

claude.ai 自身が、client_id は秘密ではないこと、シークレットはなくてよいことを、画面で言っています。

secret を発行することもできますが、個人のコネクターだと全員が各自入力する＝全員に配ることになり、もはや秘密ではありません（同じ理屈が [RFC 8252 §8.5](https://www.rfc-editor.org/rfc/rfc8252.html#section-8.5) にあります。

client_id を誰でも名乗れても、勝手にトークンを取られないのは、[Day 9](https://qiita.com/kou1046/items/365edd73a3adb813338e) でも検証した `redirect_uri` 完全一致と PKCE が止めているからです。だから個人用途は、素直に secret なしでいい。

ここまでは、個人用途の話です。使う人がそれぞれ自分で入れる形でした。claude.ai の Team や Enterprise のように、組織で使っている場合は、もう少し楽になります。組織の管理者（Owner）が、組織のコネクターとして client_id を1回だけ入れておけば、社員は「連携」を押して、各自ログインするだけです。

<p align="center"><img src="images/tenant-registration.drawio.svg" alt="claude.ai を組織で使っている場合の静的登録。上段は図1と同じで、① 提供者が認可サーバーに手で登録して client_id をもらい、② client_id = claude-ai をアナウンスする。下は claude.ai の組織（Team・Enterprise）の枠。組織の管理者（Owner）が「うちの全員分、1回入れとくわ」と言い、③ claude.ai の組織のコネクターに1回だけ入れる。④ 社員の alice・bob・carol は「連携」を押して、各自ログインするだけ。⑤ claude.ai は、ログインのとき、この client_id を名乗って認可サーバーへ来る" width="720"></p>
<p align="center"><sub><b><i>図2：claude.ai を組織で使っている場合。client_id を入れるのは組織の管理者が1回だけ、社員はログインするだけ</i></b></sub></p>

どちらの形でも、ログインは一人ひとりです。client_id を共有しても、誰が来たかは `sub` で分かれます。

## 3つの登録方法と、その優先順位

静的登録を API で自動化したのが DCR（[RFC 7591](https://www.rfc-editor.org/rfc/rfc7591)）、登録そのものをやめて URL でクライアントを名乗るのが CIMD です。MCP の仕様は、クライアントが試す順番を決めています。

1. 静的登録した情報があれば、それを使う
2. 認可サーバーが CIMD に対応していれば、CIMD
3. どちらもなければ、DCR
4. それもだめなら、ユーザーに入力してもらう

静的登録は、いちばん上です。しかも 2026-07-28 版では、DCR は非推奨になりました（後方互換のために残っているだけで、将来は消える予定）。ここまで当たり前のように使ってきた DCR が、実は一番下の扱いでした。

<!-- TODO 図：DCR（claude.ai が自分で登録）と静的登録（提供者が登録して ID を配る）を並べる。縦長 -->

DCR では、claude.ai が認可サーバーの登録の窓口（`/register`）を叩いて、自分でクライアントを作ります。静的登録では、その登録を提供者が先にやっておきます。

| | DCR（これまで） | 静的登録（今日） |
|---|---|---|
| クライアントを作るのは | claude.ai（繋ぐたびに自動） | MCP 提供者（最初に1回、手で） |
| claude.ai に入れるもの | URL だけ | URL ＋ クライアント ID（＋シークレット） |
| 登録の窓口（`/register`） | 開けておく必要がある | 閉じられる |
| クライアントの数 | 再接続のたびに増える | MCP 提供者が作った分だけ |

## クライアントの登録と、ユーザーのログインは別物

仕様：[RFC 6749 §2.2](https://www.rfc-editor.org/rfc/rfc6749#section-2.2)（client_id）、[OpenID Connect Core §2](https://openid.net/specs/openid-connect-core-1_0.html#IDToken)（sub）

ここで、個人的に混乱したことを整理しておきました。「claude.ai を認可サーバーに登録する」と、「ユーザーが認可サーバーにログインする」は、別の話です。

- クライアントの登録（claude.ai → IdP）：claude.ai というアプリを、認可サーバーに1つ覚えさせること。印は client_id（+ secret）。DCR なら claude.ai が自分で、静的登録なら提供者が手で作る。**全ユーザーで共通**。
- ユーザーのログイン（alice・bob → IdP）：その人が、自分のアカウントでログインすること。印は `sub`。**人ごとに別**。

トークンは、この2つの掛け合わせで出ます。「どのアプリ経由か（client_id）」×「誰がログインしたか（sub）」。だから client_id を全員で使い回しても、ログインは各自なので `sub` は別。メモの持ち主は `sub` で分かれます（[Day 7](https://qiita.com/kou1046/items/15c81d7decf9dddd874e)）。**クライアントを共有しても、ユーザーの隔離は崩れない。**

MCP ではごっちゃになりがちですが、OAuth 文脈の「Client」（claude.ai というアプリ）と「Resource Owner」（ログインする alice や bob）を、分けて認識しましょうという話ですね。


<p align="center"><img src="images/client-vs-login.drawio.svg" alt="クライアントの登録とユーザーのログインの違い。上から下へ。いちばん上は claude.ai（client_id = claude-ai、登録は1つ・全員で共有）で、認可サーバー（Keycloak）に client_id を名乗る（点線）。claude.ai を使う alice と bob は、それぞれ認可サーバーに各自ログインする。認可サーバーは alice のトークンと bob のトークンを発行する。どちらのトークンも、上の段は client_id = claude-ai（共通）、下の段は sub = alice、sub = bob（人ごと）。2つのトークンは MCP サーバーに届き、MCP サーバーは sub で持ち主を振り分けて、alice のメモと bob のメモに分ける。MCP サーバーは「client_id は同じでも、sub が違えば別人や」と言う" width="576"></p>
<p align="center"><sub><b><i>図3：client_id は全員共通、sub は人ごと。トークンはその掛け合わせで、メモの持ち主は sub で分かれる</i></b></sub></p>

## 静的登録で楽になること

- **クライアントが増えない**：[Day 6](https://qiita.com/kou1046/items/a9ac5eca52b1d9671959) では、再接続のたびに Keycloak のクライアント一覧が伸びていきました。静的登録なら、何度繋ぎ直しても、提供者が作った1つのままのはずです。
- **登録の窓口を閉じられる**：[Day 4](https://qiita.com/kou1046/items/e53ef45bdb4c8576ce09) では、DCR のために登録の窓口を開け、「登録できるのは 200 件まで」などのポリシーで絞りました。静的登録なら、窓口そのものを閉じられます。誰でもクライアントを作れる入口が1つ減ります。
- **誰のクライアントか分かる**：名前も設定も提供者が決めるので、一覧を見れば「これは claude.ai 用」と分かります。

## 静的登録でつらくなること


### ID とシークレットを配る

claude.ai の個人のコネクターなら、使う人がそれぞれ、自分で ID（+シークレット）を入力します。シークレットを使うなら、それを全員に配ることになります。claude.ai を組織で使っているなら、組織の管理者が1回入れれば済みます（図2、[Claude のドキュメント](https://claude.com/docs/connectors/custom/add-unlisted)）。

### テナントの数だけ登録する

[Day 8 のやり方1](https://qiita.com/kou1046/items/edd5128cedd69bf2660c#%E3%82%84%E3%82%8A%E6%96%B91url-%E3%81%A7%E9%81%B8%E3%81%B0%E3%81%9B%E3%82%8B)は、テナントごとに realm を分けました。realm はクライアントも丸ごと別です。静的登録だと、テナントが増えるたびに、その realm に claude.ai 用のクライアントを手で作ることになります。DCR なら、claude.ai が realm ごとに勝手に登録していました。

<p align="center"><img src="images/tenants-x-realms.drawio.svg" alt="テナントを realm で分けた場合の静的登録。上に提供者（MCP サーバーの運営）がいて「テナントが増えるたびに、これ全部手でやるんか…」と言う。① 提供者は、認可サーバー（Keycloak）の中の realm: tenant-a、realm: tenant-b、realm: tenant-… のそれぞれに、claude.ai 用のクライアントを手で登録する。② realm ごとに別の client_id（tenant-a の client_id、tenant-b の client_id …）を、組織ごとにアナウンスする。それぞれ A 社の組織、B 社の組織、…社の組織に届き、各組織の管理者が1回入れる。3列目は薄く描かれていて、テナントが増えるたびに列が1つ増えることを表す" width="641"></p>
<p align="center"><sub><b><i>図4：テナントを realm で分けると、realm の数だけ client_id を作って配ることになる</i></b></sub></p>

図2 は、realm が1つの場合です。テナントを realm で分けると、client_id も realm ごとに別になります。提供者は、顧客の組織ごとに別の client_id を作ってアナウンスし、それぞれの組織の管理者が1回ずつ入れる。社員の手間は変わりませんが、提供者の手間は組織の数だけ増えます。

ただしこれは、テナントを realm で分けた場合（[Day 8 やり方1](https://qiita.com/kou1046/items/edd5128cedd69bf2660c#%E3%82%84%E3%82%8A%E6%96%B91url-%E3%81%A7%E9%81%B8%E3%81%B0%E3%81%9B%E3%82%8B)）の話です。Keycloak Organizations のように1つの realm で複数テナントを持つなら（[Day 8 やり方2](https://qiita.com/kou1046/items/edd5128cedd69bf2660c#%E3%82%84%E3%82%8A%E6%96%B92%E3%83%AD%E3%82%B0%E3%82%A4%E3%83%B3%E7%94%BB%E9%9D%A2%E3%81%A7%E9%81%B8%E3%81%B0%E3%81%9B%E3%82%8B)）、クライアント登録は1つで済みます。同じ client_id を各 realm に手で作り直すこともできますが、名前が同じだけの別登録なので、手間は realm の数ぶん変わりません。

### 繋いでくるクライアントの数だけ登録する

[Day 10](https://qiita.com/kou1046/items/e510a49470bbe8616261) で見たとおり、ChatGPT も受けたくなると、戻り先（`redirect_uri`）がクライアントごとに違います。claude.ai 用、ChatGPT 用、と1つずつ作ることになります。

<p align="center"><img src="images/clients-x-redirect.drawio.svg" alt="繋いでくるクライアントごとの静的登録。上に提供者（MCP サーバーの運営）がいて「クライアントが増えるたびに、また登録するんか…」と言う。① 提供者は、認可サーバー（Keycloak、realm は1つ）に、claude.ai 用、ChatGPT 用、… 用のクライアントを1つずつ手で登録する。それぞれ redirect_uri が違い、claude.ai 用は claude.ai/…、ChatGPT 用は chatgpt.com/…。② それぞれの client_id を、それぞれのアプリ（claude.ai、ChatGPT、…）へ。3列目は薄く描かれていて、繋いでくるクライアントが増えるたびに列が1つ増えることを表す" width="631"></p>
<p align="center"><sub><b><i>図5：戻り先（redirect_uri）がクライアントごとに違うので、繋いでくるクライアントの数だけ登録が要る</i></b></sub></p>

### 掛け算で増える

テナント × 繋いでくるクライアント。静的登録の手間は、掛け算で増えていきます。

ただし、この掛け算を背負うのは、ほぼ提供者です。使う側（各テナントの管理者）は、自分の client_id を1回入れるだけ。つらみは、登録して配る側に集まります。

<!-- TODO 図：テナント（realm）× クライアント（claude.ai・ChatGPT・…）のマス目。DCR なら全部自動、静的登録なら全部手作業 -->

そして、この面倒さが、危ない近道を招きます。クライアントごとに `redirect_uri` を登録するのが億劫で、「いっそワイルドカード（`https://*`）にして、どこからでも通るようにすれば、もう足さなくて済む」と、サボりたくなる。たしかにラクにはなりそうです。でも、それをやると何が起こるのか。次の節で、じっくり見ます。

## redirect_uri の登録をサボると、関係ない人に被害が出る

今回のクライアントは secret なし（public client）。client_id は公開なので、「この認可コードを、本物の claude.ai にだけ返す」を守っているのは、`redirect_uri` の完全一致だけです。ワイルドカードにすると、その唯一の砦が外れます。

<p align="center"><img src="images/lazy-wildcard.drawio.svg" alt="redirect_uri の登録をサボったときの攻撃のシーケンス図。登場人物は左から、提供者、攻撃者（赤）、alice、Keycloak、claude.ai（本来の戻り先、薄く）。提供者は「クライアント増えるたびに足すの面倒や。全部 https://* でええやろ」と言い、client：claude-ai の redirect_uri を https://* で登録する（サボり）。攻撃者はログイン URL を組み立てる。client_id は公開なので、redirect_uri だけ自分のサーバーにする。攻撃者は alice に罠リンクを踏ませ、alice は GET /authorize（redirect_uri = 攻撃者）で Keycloak へ行く。Keycloak は本物のログイン画面を出し、alice はふつうにログインする。redirect_uri の照合は、登録が https://* なので攻撃者の戻り先も通る。認可コードは攻撃者へ届き、claude.ai には届かない" width="798"></p>
<p align="center"><sub><b><i>図6：提供者が redirect_uri の登録をサボると、被害に遭うのは無関係な alice</i></b></sub></p>

外れると、公開の client_id で攻撃者がログイン URL を組み、戻り先だけ自分に差し替えて alice に踏ませれば、alice の認可コードが攻撃者へ届きます（詳しい筋は [Day 9 の①](https://qiita.com/kou1046/items/365edd73a3adb813338e#redirect_uri-%E3%81%8C%E3%82%86%E3%82%8B%E3%81%84%E3%81%A8)）。Day 9 で最強だった PKCE も、ここでは効かない。URL を組むのは攻撃者なので、合言葉も攻撃者のものだからです。

こんなワイルドカード登録、現実にやる人はまずいないとは思いますが。でも、設定としてはできてしまう。できるなら、やってみます。

## 作ってみる

### 作るもの

[Day 6](https://qiita.com/kou1046/items/a9ac5eca52b1d9671959) の構成（MCP サーバーがトークンを確かめる、realm は1つ）を土台に、claude.ai の登録のしかただけを、DCR から静的登録に変えます。MCP サーバーは、そのまま使います。

#### Keycloak（Day 6 から変更）

- claude.ai 用のクライアントを、手で1つ作る（提供者の作業）
  - client_id は `claude-ai`
  - public client（secret なし）。PKCE は S256 を必須にする
  - 戻り先（`redirect_uri`）は、既定では claude.ai の `https://claude.ai/api/mcp/auth_callback` だけ（完全一致）。サボった状態（`https://*`）に切り替えられるようにする
- DCR の窓口（`/register`）を閉じる

#### 確かめる道具（新しく足す）

- 認可の入口を、`claude-ai` の client_id のまま、戻り先だけ変えて叩く（claude.ai の戻り先／よその戻り先）。Keycloak が通すか弾くかを見る
- realm のクライアントを数える。繋ぎ直しても増えないことを見る

### 公開する

[Day 6](https://qiita.com/kou1046/items/a9ac5eca52b1d9671959) と同じく、Keycloak と MCP サーバーを、別々のトンネルで出します。構成も Day 6 のままで、変えたのは claude.ai の登録のしかた（DCR → 静的登録）だけです。

<p align="center"><img src="images/architecture.drawio.svg" alt="claude.ai から MCP サーバーと Keycloak までの構成（Day 6 と同じ）。claude.ai が、トンネルで出した MCP サーバーと Keycloak に繋ぐ。nginx は、ログイン画面まわりだけ誰でも通し、管理画面は外に出さない" width="720"></p>
<p align="center"><sub><b><i>図9：構成は Day 6 と同じ。変えたのは、claude.ai 用クライアントの登録を DCR から静的登録にしたところだけ</i></b></sub></p>

### 実際に作ったもの

- https://github.com/kou1046/advent2026-mcp-authz/tree/main/days/12-11-pre-registration

前提

- Docker、make、jq、openssl

```sh
make tunnel             # 立ち上げて、claude.ai に登録する URL を出す
make probe              # 認可の入口を、claude.ai の戻り先／よその戻り先で叩き、通れば alice でログインして、認可コードの返し先を見る
make clients            # realm のクライアントを数える
WILDCARD=1 make kc      # redirect_uri を https://* にする（サボった状態）
make kc                 # redirect_uri を完全一致に戻す
make down               # 試し終わったら、トンネルごと止める
```

claude.ai のカスタムコネクターには、`make tunnel` が出す URL を登録し、「独自の OAuth クライアントを使用する」で、クライアント ID に `claude-ai` を入れます（シークレットは空）。

## 試してみる

さっきの近道、「`redirect_uri` をワイルドカードにすれば、クライアントが増えても登録し直さなくて済む」を、実際にやってみます。本当にラクになるのか、何か起こるのか。

下ごしらえ：静的登録した claude.ai 用のクライアントで、一度ふつうに繋いでおきます（提供者が Keycloak に登録 → 使う側が claude.ai に client_id を入れる）。そのあと、このクライアントの `redirect_uri` を、ワイルドカードにサボってみます。

### 静的登録で繋ぐ

`make tunnel` で立ち上げて、claude.ai のカスタムコネクターに URL を入れ、「独自の OAuth クライアントを使用する」で `claude-ai` を入れます。

<p align="center"><img src="images/ss-01-connector-settings.png" alt="claude.ai のカスタムコネクタを追加する画面。認証は「今すぐサインイン」（検出済み）。OAuth クライアントは「独自の OAuth クライアントを使用する」を選び、OAuth クライアント ID に claude-ai を入れている。「自動的に登録」にも「検出済み」の札が付いている" width="400"></p>
<p align="center"><sub><b><i>図7：「独自の OAuth クライアントを使用する」で、client_id に claude-ai を入れる</i></b></sub></p>

よく見ると、「自動的に登録」にも「検出済み」の札が付いています。DCR の窓口は閉じてあるのに。認可サーバーのメタデータに登録の窓口（`registration_endpoint`）が書いてあるだけで、claude.ai は「DCR が使える」と判断しているようです。窓口が本当に開いているかまでは、見ていません。

「連携」を押すと、ログイン画面が出て、alice でログインできました。メモの読み書きも通ります。

<p align="center"><img src="images/ss-02-chat.png" alt="claude.ai のチャット。「sample mcp でメモ書いて一覧してみて。」に対して、メモを書くとメモを読むを使い、書き込みと一覧の取得ができたと答えている" width="560"></p>
<p align="center"><sub><b><i>図8：静的登録したクライアントで繋がり、メモの読み書きまで通った</i></b></sub></p>

コネクターを切って、もう一度「連携」しても、クライアントの一覧は1つのままです。

```text
$ make clients
クライアントの数: 1
  claude-ai  redirect_uris=["https://claude.ai/api/mcp/auth_callback"]
```

[Day 6](https://qiita.com/kou1046/items/a9ac5eca52b1d9671959) の DCR では、繋ぎ直すたびに1つずつ増えていました。増えない。これは地味にうれしい。

### めんどいからサボるぜ：redirect_uri をワイルドカードに

面倒なので、戻り先を `https://*` にします（`WILDCARD=1 make kc`）。これで、クライアントが増えても登録し直さなくていい、はず。そのうえで `make probe` を叩きます。中身は、ざっくりこんなスクリプトです。

```sh
# make probe（概略）：client_id=claude-ai のまま、戻り先だけ変えて叩く
for redirect in "claude.ai の戻り先" "https://attacker.example/callback"; do
  # 1. 認可の入口を叩く（Keycloak では …/openid-connect/auth）：?client_id=claude-ai&redirect_uri=$redirect&...
  # 2. 出たログイン画面に、alice でログイン（本物の攻撃では、罠リンクを踏んだ alice が自分でログインする）
  # 3. リダイレクト先の ?code=... を拾って、どこへ返されたか表示
done
```

出力は、手元で流したものです（なので `iss` は `127.0.0.1`）。

```text
$ WILDCARD=1 make kc
$ make probe
--- claude.ai の戻り先
  入口: 200 通った（ログイン画面が出る）
  ログイン後: 認可コードの返し先 →
    https://claude.ai/api/mcp/auth_callback?state=probe&session_state=664a1a8d-1c2c-f8f3-6dce-879f5f23a088&iss=http%3A%2F%2F127.0.0.1%3A8082%2Frealms%2Fmcp&code=2daf474d-72e4-289e-1376-26e921652c66.664a1a8d-1c2c-f8f3-6dce-879f5f23a088.685f9ee4-d000-49f6-bc04-2ce7e5f8b013
--- よその戻り先（https://attacker.example/callback）
  入口: 200 通った（ログイン画面が出る）
  ログイン後: 認可コードの返し先 →
    https://attacker.example/callback?state=probe&session_state=4c9aa9a3-1661-5a76-df71-a54f89ef6ce2&iss=http%3A%2F%2F127.0.0.1%3A8082%2Frealms%2Fmcp&code=6e72fb08-69e3-284e-619a-8132a9e392a6.4c9aa9a3-1661-5a76-df71-a54f89ef6ce2.685f9ee4-d000-49f6-bc04-2ce7e5f8b013
```

通った。alice が本物のログイン画面でふつうにログインしただけなのに、認可コードは `attacker.example` に返されています。claude.ai の戻り先は、相変わらず問題なく通る。なので、ふだん使っているぶんには、何も壊れていないように見えます。これが怖い。

完全一致に戻すと（`make kc`）、よその戻り先は入口で弾かれます。ログイン画面すら出ません。

```text
--- よその戻り先（https://attacker.example/callback）
  入口: 400 弾かれた（Invalid parameter: redirect_uri）。ログイン画面も出ない
```

これは [Day 9 の①](https://qiita.com/kou1046/items/365edd73a3adb813338e#redirect_uri-%E3%81%8C%E3%82%86%E3%82%8B%E3%81%84%E3%81%A8)の穴そのものです。認可コードが攻撃者の行き先に届けば、あとはトークンに換えられる。**手間をケチってワイルドカードにした瞬間、Day 9 で塞いだ穴が、また開く。**

## 感想

静的登録、単純だからこそ使いやすそうというのが正直なところです。

クライアントは1つのまま増えないし、登録の窓口も閉じられる。client_id は公開でいいし、secret がなくても PKCE があれば守れる。

つらそうなのは、MCP 提供者の手作業です。テナントやクライアントが増えれば、realm ごと・戻り先ごとに登録し直すことになり、掛け算で積み上がる。何百、何千とかになるとどうしてるのかな。

今回は claude.ai だけで試しましたが、ChatGPT の戻り先は、条件によってはコネクターごとの ID が入った URL になるそうです（[OpenAI のドキュメント](https://developers.openai.com/apps-sdk/build/auth)）。そうなると、クライアントを足すたびに、戻り先を調べて登録し直すことになる。`https://*` にしたくなる気持ち、わかります。

でも、そこでサボると、穴を開けるのは MCP 提供者なのに、被害に遭うのは無関係な alice でした。

つらみの正体は、面倒さそのものより、面倒だからサボって穴を開けたくなること。やっぱり一番の脆弱性は人間なんだ。


## 次回

次回はもはや推奨されてない DCR です。手で登録するつらみを知ったうえで、DCR が何を肩代わりして、代わりにどんな入口を開けてしまうのかを見ます。
