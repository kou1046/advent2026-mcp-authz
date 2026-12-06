---
title: PKCE しか勝たん。OAuth の守りを一つずつぶっ壊して殴ってみる
tags: MCP OAuth Keycloak Claude PKCE
---

## 今日の問い

これまで、MCP サーバーに繋ぐクライアントは、ずっと claude.ai でした。[前回（Day 8）](https://qiita.com/kou1046/items/edd5128cedd69bf2660c)まで、claude.ai を実際に繋いで、MCP サーバーの登録・トークン検証・マルチテナントを試してきています。ログを見ると、claude.ai はログインのたびに、`code_challenge`（PKCE）と `state` をきちんと付けてきます。

```
GET /realms/tenant-a/protocol/openid-connect/auth
  ?response_type=code
  &client_id=…
  &redirect_uri=https://claude.ai/api/mcp/auth_callback
  &code_challenge=…&code_challenge_method=S256
  &state=…
  &scope=…&resource=…
```

MCP の仕様でも、PKCE は必須になっています。では、もし PKCE がなかったら、何が起きるのでしょうか。

とはいえ、claude.ai に「PKCE を省いて」とは頼めません。そこで今回は、claude.ai と同じことをする小さな web アプリを手元で作って、自分がクライアントになってみます。付けるもの、省くものを、自分で選べるようにします。

**ログインを守る `redirect_uri`・`state`・PKCE。1つずつ外していくと、攻撃はどこで止まり、どこで通ってしまうのでしょうか。とくに `state` と PKCE は、似ているようで、守れるものが違います。**

## TL;DR

- 守りは `redirect_uri`・`state`・PKCE の3つ。確かめるのは、`redirect_uri` と PKCE が認可サーバー、`state` がクライアント。守る人も場所も違う。
- `state` を外しても PKCE があれば塞がる。でも逆はない。
- PKCE は、認可コードが漏れても守る。ただしハッシュしていない（`plain`）と無意味。**認可サーバーで PKCE を必須にしよう。**
- ただし `redirect_uri` の穴だけは PKCE で肩代わりできない（攻撃者が自分でログイン URL を組み立てるから）。完全一致で弾くしかない。
- 以上は、手元のアプリで守りを一つずつぶっ壊して確かめたよ

## ログインの流れを守っている3つの部品

claude.ai のログイン（認可コードフロー）には、守りの部品が3つ入っています。

| 部品 | 何を確かめるか | 確かめる人 | ないと、何が起きそうか |
|---|---|---|---|
| `redirect_uri` | 認可コードを、どこへ返すか | 認可サーバー（登録されたリダイレクト先と比べる） | 認可コードが、攻撃者のところへ返される |
| `state` | 戻ってきた返事が、自分が始めたログインのものか | クライアント（認可サーバーはそのまま返すだけ） | 攻撃者のログインの結果を、被害者に掴ませる（ログイン CSRF） |
| PKCE（`code_challenge` と `code_verifier`） | 認可コードを `/token` に持ってきたのが、ログインを始めた本人か | 認可サーバー（`/token` で突き合わせる） | 盗まれた認可コードが、そのままトークンに換えられる |

似たものに、OIDC の `nonce` もあります。こちらは ID トークンが自分のログインのものかを、クライアントが確かめるための値です。MCP サーバーに渡るのはアクセストークンなので、今回は扱いません。

<p align="center"><img src="images/three-guards.drawio.svg" alt="認可コードフローに3つの部品を書き込んだシーケンス図。クライアントは state と合言葉（code_verifier）を作って隠しておく。ブラウザ経由で、state、redirect_uri、code_challenge（合言葉のハッシュ）を付けて Keycloak の /auth へ。① Keycloak が redirect_uri を確かめる。ログインと同意のあと、認可コードと state が redirect_uri へ戻る。② クライアントが state を確かめる（さっきのログインの続きかを見る）。/token に認可コードと合言葉を送る。③ Keycloak が、合言葉のハッシュが code_challenge と合うかを確かめる。アクセストークンが返る" width="560"></p>
<p align="center"><sub><b><i>図1：ログインの流れの中で、3つの部品はここで確かめられる</i></b></sub></p>

MCP の仕様（[2026-07-28 版の Security Considerations](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization/security-considerations)）では、それぞれこう決められています。

| 部品 | クライアントに求めること | 認可サーバーに求めること |
|---|---|---|
| `redirect_uri` | 認可サーバーに登録しておく（MUST）。`localhost` か HTTPS にする（MUST） | 登録済みの値と完全一致するか確かめる（MUST） |
| `state` | 付けて、戻ってきた値を確かめる（SHOULD） | とくになし |
| PKCE | 実装する（MUST）。使えるなら `S256`（MUST）。認可サーバーのメタデータに `code_challenge_methods_supported` がなければ、先へ進まない（MUST） | OpenID Connect のメタデータを出すなら、`code_challenge_methods_supported` を載せる（MUST） |

PKCE の MUST は、ほとんどがクライアントの側に並んでいますね。MCP の仕様には、認可サーバーに「`code_challenge` のないリクエストは断れ」と直接求める文は見当たらず、「OAuth 2.1 を実装すること」とだけあります。

では、その OAuth 2.1 本体はどうでしょう。最新の draft（`draft-ietf-oauth-v2-1-13`）を見ると、認可サーバー側にもはっきり MUST が並んでいました。

- public client からの、`code_challenge` が無い認可リクエストは拒否する（MUST。§4.1.2.1）
- `/token` では「認可リクエストに `code_challenge` があったとき**に限り** `code_verifier` が来る」ことを検証し、片方だけなら拒否する（MUST。§4.1.3）
- `S256` はサーバーの実装必須（MTI）。クライアントは `S256` が使えるなら `S256` を使う（MUST。§4.1.1）

つまり「認可サーバーで PKCE を必須にする」は、親切な運用というより **OAuth 2.1 の MUST** でした。MCP が認可サーバーに「OAuth 2.1 を実装せよ」とだけ書いていたのは、この MUST をまるごと指していたわけです。

`state` は MUST ではなく SHOULD でした。

今回の主役は PKCE です。仕組みはこうです。

1. クライアントは、ログインを始めるときに、ランダムな文字列（`code_verifier`）を作って、手元に隠しておく
2. そのハッシュ（`code_challenge`）だけを、ログインのリクエストに付ける。認可サーバーはそれを、このあと出す認可コードと結び付けて覚えておく
3. 認可コードを `/token` でトークンに換えるときに、隠しておいた `code_verifier` を出す
4. 認可サーバーは、`code_verifier` のハッシュが、その認可コードと結び付けて覚えておいた `code_challenge` と合うかを確かめる

認可コードだけを盗んでも、`code_verifier` は持っていないので、トークンには換えられない、というわけです。本当にそうなるのか、確かめてみます。

## 攻撃者の目で、穴を探す

守る側ではなく、攻撃者の側に立ってみます。3つの値は、そろっていれば攻撃を止める。裏を返せば、どれか1つでも欠けていれば、そこが穴になります。攻撃者が狙うのは、そこです。

<p align="center"><img src="images/attack-success.drawio.svg" alt="正しい流れ（黒）に、攻撃が成立するルート（赤）を重ねたシーケンス図。クライアント・Keycloak・攻撃者の3本。黒＝正規、赤＝攻撃で、同時には起きない。①②③はそれぞれ、赤い矢印と黒い成立バーが赤い点線で1つに囲まれている。GET /auth のあと、ユーザーがログインして同意すると認可コードが出る。ここで ① redirect_uri を完全一致で見ていないと、認可コードが攻撃者の行き先へ届く（戦利品：攻撃者が認可コードを /token に送ると被害者のトークンを盗める）。② クライアントが state を見ていないと、攻撃者が組み立てた URL をエンドユーザーに踏ませ、ブラウザが callback にコードを届けてしまう（戦利品：エンドユーザーが攻撃者のアカウントで利用させられる）。③ POST /token のところで PKCE が無いと、盗んだ認可コードがトークンになる（戦利品：被害者のトークンでメモを読み書き）。①②③は図1の守りが確かめる場所と同じ" width="680"></p>
<p align="center"><sub><b><i>図2：黒が正しい流れ、赤が攻撃の成立ルート。どこが開いていると、同じ場所で成立するか</i></b></sub></p>

### ①　`redirect_uri` がゆるいと

`redirect_uri` は `/auth` の GET クエリに平文で載っているので、攻撃者は同じ URL を組み立て、そこだけ自分の行き先に差し替えて被害者に踏ませます。認可サーバーが登録済みの値と完全一致で確かめていれば、差し替えた行き先は弾かれます。でも、前方一致やワイルドカードで「だいたい合っていれば通す」ゆるい照合になっていると、攻撃者の行き先も合ってしまい、認可コードがそのまま攻撃者に届きます。あとは `/token` に持っていくだけ。

### ②　`state` を見ていないと

`state` は、戻ってきた callback を「自分が始めたログイン」に結びつける印で、相手が誰かを確かめるものではありません。クライアントがこれを照合しないと、他人のログインの続きでも、そのまま受け取ってしまう。攻撃者は、自分のアカウントでログインを済ませて、認可コード入りのリダイレクトを被害者に踏ませます。`state` を見ていないクライアントは、何も疑わずに攻撃者のアカウントでログインを終えてしまう。被害者は、自分のつもりで、攻撃者の箱にメモを書き込みます（ログイン CSRF）。

ただし PKCE があれば、ここは `state` 抜きでも塞がります。被害者のクライアントは `/token` で `code_verifier` を出すのに、攻撃者の認可コードには `code_challenge` が結び付いていない。噛み合わないからです。

### ③　PKCE が無いと

本命はここです。攻撃者は、被害者の認可コードそのものを盗み（ログや Referer、open redirect から漏れることがあります）、`/token` に持っていく。PKCE があれば `code_verifier` を出せずに弾かれますが、無ければ、コードだけでトークンになります。被害者のトークンは、被害者のメモへの鍵です。

そろっていれば、全部閉じています。でも「そろっていれば」が曲者です。本当に通るのか、手元で確かめます。claude.ai 自身は守りを外せないので、同じ役のミニ版を作って、この穴を1つずつ開けていきます。

## 作ってみる

### 作るもの

擬似クライアントは、ブラウザでログインして、メモを読み書きする、claude.ai のミニ版です。作りは、こうしました。

- public client（`client_secret` なし）。だから `/token` で本人を名乗る証明は PKCE だけ。claude.ai も public client なので揃えています
- `state` と `code_verifier` は、サーバー側の session に隠す。ブラウザには出さない
- `/callback` は、自分で始めたログイン（pending）でなければ門前払いにする

作る web は2つです。

| 役 | 中身 |
|---|---|
| 擬似クライアント（被害者のアプリ） | 上のメモアプリ。claude.ai 役。ページの下に、その段の罠を出す「攻撃者ゾーン」を仕込む。③のために、`/callback`（門前払い画面を含む）の Referrer-Policy をゆるく（`unsafe-url`）しておく |
| 攻撃者ページ | 攻撃者が別ホスト（`attacker.localhost`）に置くページ。拾った認可コードが流れてくる**収集ログ**。各コードから `/token` で戦利品まで。Referer で漏れたコードも、ここに並ぶ |

全体の構成は、こうします。

<p align="center"><img src="images/architecture.drawio.svg" alt="今回の構成図。すべてローカル（Docker）。被害者のブラウザとサービス（擬似クライアント・Keycloak・MCP・Postgres）を localhost の枠にまとめ、攻撃者だけ別ホスト attacker.localhost の赤い枠に分ける。左から右へ、被害者 alice（ブラウザ）→ 擬似クライアント（claude.ai 役）→ Keycloak（認可サーバー、/auth・/token）と MCP サーバー（Bearer でメモ）、MCP サーバーから Postgres へ。攻撃者ホストの枠には攻撃者 mallory と攻撃者ページ（拾ったコードの収集ログ、各コードを /token へ）。被害者のブラウザから攻撃者ホストへ赤い点線の矢印が localhost の枠をまたいで伸びていて、/callback がゆるい Referrer-Policy のとき、ブラウザが Referer に /callback?code を乗せて攻撃者ホストへ漏らす。攻撃者はそれを自分のアクセスログで拾う" width="720"></p>
<p align="center"><sub><b><i>図3：今回の構成。被害者側は localhost にまとめ、攻撃者だけ別ホスト。認可コードは Referer に乗って枠をまたいで漏れ、攻撃者が自分のログで拾う</i></b></sub></p>

claude.ai では省けない守りを、擬似クライアントの側では起動時に切り替えられるようにします。あわせて、メモ帳の下に出す「攻撃者ゾーン」（後述）も、段ごとに切り替えます。どれも `make up` に環境変数で渡します。

| 環境変数 | 中身 |
|---|---|
| `NO_STATE=1` | 戻ってきた `state` を照合しない |
| `PKCE=off` / `PKCE=plain` | `code_challenge` を付けない／`plain`（ハッシュせず送る）にする（既定は `S256`） |
| `ATTACK=steal` / `csrf` / `pkce` | メモ帳下部の攻撃者ゾーンに、①②③のどの罠を出すか |

今回試すのは、クライアントと認可サーバーのあいだのやり取りです。認可サーバーと MCP サーバーは、この実験に要るぶんだけの、小さな構成にします。

| | 中身 |
|---|---|
| Keycloak | realm は1つ。ユーザーは被害者（alice）と攻撃者（mallory）の2人。擬似クライアントは、DCR ではなく最初から登録しておく。PKCE を必須にする設定と、しない設定を切り替えられるようにする。`redirect_uri` の登録も、完全一致とワイルドカードを切り替えられるようにする |
| MCP サーバー | トークンを確かめて、メモを持ち主（トークンの `sub`）で分ける。メモは Postgres に置く。今回の主役はクライアント↔認可サーバーなので、ここは普通の REST API でも足りるが、前回までの MCP サーバーをそのまま使い回している |
| ホスト分け | 擬似クライアント・Keycloak・MCP はまとめて扱い、攻撃者だけ別ホスト（`attacker.localhost`）にする。普通、攻撃者は別のところにいるので。ホスト名を分けると別オリジン＋別 Cookie になり、本番の「攻撃者は別サイト」に近づく（`*.localhost` はループバックに解決されるので hosts いじりは不要） |

<!-- 画面の見た目は claude.ai に似せず、ただのメモアプリにする -->

### 実際に作ったもの

- https://github.com/kou1046/advent2026-mcp-authz/tree/main/days/12-09-break-pkce

擬似クライアントと攻撃者ページ、それに [Day 7](https://qiita.com/kou1046/items/15c81d7decf9dddd874e) 相当の MCP サーバー・Keycloak・Postgres を、`docker compose` でまとめました。Docker と make、jq があれば、`make up` 一発で realm とクライアントの登録まで済みます。

```sh
make up        # 立ち上げ（守りは全部あり・完全一致・ゾーンは①）
make kc        # realm は作り直さず、認可サーバー側のトグルだけ入れ替える
make down      # 止める
```

守りも、攻撃者ゾーンに出す罠も、起動コマンドの環境変数で切り替えます。擬似クライアント側（`NO_STATE`・`PKCE`・`ATTACK`）は起動時に決まるので、変えるには `make up` し直します。認可サーバー側は `make kc` でも入れ替えられます。

```sh
WILDCARD=1 make kc        # redirect_uri をワイルドカードでも登録する（①）
PKCE_REQUIRED=1 make kc   # Keycloak で PKCE を必須にする（③を締める）
```

段に対応する起動コマンドは、各段の頭に載せます。メモ帳の ⚙設定は、いま効いている守りを見るだけの表示用です。

触る入口は3つです（`*.localhost` はブラウザでループバックに解決されるので、hosts いじりは不要）。

| URL | 何 |
|---|---|
| `http://app.localhost:3000` | メモ帳（擬似クライアント、claude.ai 役）。下部に攻撃者ゾーン |
| `http://attacker.localhost:4000` | 攻撃者ページ（別ホスト＝別オリジン）。拾ったコードの収集ログ |
| `http://127.0.0.1:8180/admin/` | Keycloak の管理画面（`admin` / `admin`） |

### メモ帳と、攻撃者ゾーン

メモ帳（擬似クライアント）を開くと、こんな画面です。ログインして、メモを一覧して、下のフォームから足す。それだけの、ごく普通のメモアプリです。上の青いバーは、いま効いている守り（この時点では `state` あり・PKCE S256）を映しています。

<p align="center"><img src="images/ss-step1-02-memos.png" alt="メモ帳の画面。ログイン中 alice、メモ2件（私の本当の秘密／サービスA のパスワードメモ）、タイトルと本文の追加フォーム、そのさらに下に赤い斜線の攻撃者ゾーン" width="520"></p>
<p align="center"><sub><b><i>メモ帳（擬似クライアント）の全体。いちばん下の赤い斜線が攻撃者ゾーン</i></b></sub></p>

ページのいちばん下、赤い斜線で囲ったブロックが**攻撃者ゾーン**です。本来は別サイトやメールにあるはずの攻撃者の仕掛けを、一画面で追えるように被害者ページの下に埋め込んであります（`ATTACK` で①②③を切り替え）。埋め込んだのは罠の**引き金**（リンクやフォーム）だけで、ブラウザの挙動は攻撃者サイトにあった場合と同じ。肝心の漏洩は、ちゃんと別ホスト（`attacker.localhost`）に届きます。以降「ゾーンの◯◯を踏む」と言ったら、この下部ブロックのことです。

攻撃者ページ（`attacker.localhost`）のほうは攻めの道具を持たず、ゾーンで拾えた認可コードが流れてくる**収集ログ**です。

## 試してみる

段ごとに、まずシナリオ（mallory と alice が何をするか）を確かめてから、実際に動かします。

先に、6段でツマミをどう動かすかの地図です（結果はまだ伏せます）。1つずつ守りを足したり外したりしていきます。

| 段 | `redirect_uri` | `state` | PKCE | ゾーン |
|---|---|---|---|---|
| 1 | ワイルドカード | — | — | ① `steal` |
| 2 | 完全一致 | 照合しない | なし | ② `csrf` |
| 3 | 完全一致 | 照合しない | S256 | ② `csrf` |
| 4 | 完全一致 | 照合する | なし | ③ `pkce` |
| 5 | 完全一致 | 照合する | S256 | ③ `pkce` |
| 6 | 完全一致 | 照合する | plain（クライアントの設計ミス） | ③ `pkce` |

各段の頭に、そのときの `make` コマンドを置きます。前の段からどのツマミを動かしたかも、そこで一言添えます。

### 段1：`redirect_uri` をゆるめて、差し替える

> **シナリオ**
> - 認可サーバーの管理者が、`redirect_uri` をワイルドカードで登録してしまう
> - mallory が、ログイン URL の `redirect_uri` だけ自分の `http://attacker.localhost:4000/steal` に差し替えて組み立てる
> - alice に、なんらかの手段でそのリンクを踏ませる
> - alice が本物の画面で正しくログインすると、認可コードが alice のメモ帳ではなく mallory の `/steal` に届く
> - 認可コードを手に入れた mallory は、それを `/token` に載せて alice の token を取得する

<p align="center"><img src="images/atk1.drawio.svg" alt="攻撃者 mallory・被害者 alice・Keycloak の簡略シーケンス図。mallory が redirect_uri を自分の /steal に差し替えたログイン URL を組み立て、alice に罠リンクを踏ませる。alice のブラウザが GET /auth（redirect_uri＝攻撃者の /steal）を送ると、Keycloak の ① redirect_uri チェック（登録された Valid Redirect URIs と照合）に入る。ゆるい（ワイルドカード登録）なら、合ってしまい、認可コードが /steal へ届く（○）。完全一致（既定）なら、Invalid redirect_uri で弾かれる（✕）。戦利品（ゆるいと）：攻撃者が認可コードを /token でトークンに換え、なりすます。完全一致なら、ここで弾かれる" width="480"></p>
<p align="center"><sub><b><i>図4：段1。ゆるめる（ワイルドカード）と認可コードが攻撃者に届き、完全一致なら弾かれる</i></b></sub></p>

認可サーバーの `redirect_uri` 登録をワイルドカードにゆるめた状態で起動します。

```sh
WILDCARD=1 make up
```

メモ帳を開くと、トップに赤い警告が出ています。わかりやすいように、`redirect_uri` がワイルドカードのときは警告を表示するようにしています。

<p align="center"><img src="images/ss-step1-04-wildcard-warn.png" alt="メモ帳のトップに赤い警告。redirect_uri がワイルドカード登録になっています、という注意書き" width="520"></p>
<p align="center"><sub><b><i>段1：`redirect_uri` がワイルドカードのときに出る警告</i></b></sub></p>

ここで、ゾーンの「🎁 プレゼントを受け取る」を踏みます。すると出てくるのは——偽サイトでも、作り物でもなく、**本物の Keycloak のログイン画面**です。URL も `127.0.0.1:8180`、いつもの認可サーバー。見慣れた画面なので、alice は何の疑いもなくログインします。

<p align="center"><img src="images/ss-step2-04-alice-login.png" alt="Keycloak の本物のログイン画面。MEMO のロゴ、Sign in to your account、Username と Password の入力欄" width="420"></p>
<p align="center"><sub><b><i>段1：ゾーンのリンクから出てくるのは、本物の Keycloak ログイン画面</i></b></sub></p>

ところが、このログイン URL は `redirect_uri` だけが攻撃者の `http://attacker.localhost:4000/steal` に差し替わっています。alice が正しくログインを済ませたその瞬間、ログインの結果（認可コード）は、alice のメモ帳ではなく攻撃者の `/steal` に送られます。攻撃者ページはそれをすかさず `/token` でトークンに換えて、alice のメモまで読み上げました。

<p align="center"><img src="images/ss-step1-05-loot.png" alt="攻撃者ページ。💀 攻撃者は alice の token を盗みました、の下に alice のメモ一覧（私の本当の秘密／サービスA のパスワードメモ）が戦利品として並ぶ" width="560"></p>
<p align="center"><sub><b><i>段1：攻撃者ページに並んだ戦利品。alice のメモが丸ごと読まれている</i></b></sub></p>

ワイルドカード、別ホスト（`attacker.localhost`）まであっさり通りました。alice は何もミスしていません。本物のログイン画面で、正しくログインしただけ。怪しいところは一つもないのに、`redirect_uri` が差し替わっているだけで、秘密が丸ごと攻撃者の手に渡ります。「だいたい合っていれば通す」が、どれだけ緩いか。

`redirect_uri` は、ワイルドカードではなく完全一致で検証しましょう。

### 段2：`state` なし＋PKCE なしで、ログイン CSRF

> **シナリオ**
> - mallory が自分のアカウントでログインを始め、認可コード入りの `/callback` URL を手に入れる
> - alice はメモアプリでログイン画面を開いたまま、別の作業をしてしまった（擬似クライアントは戻りを待つ＝pending の状態）
> - mallory が、自分の認可コード入りの罠リンクを alice に踏ませる
> - `state` を照合しないクライアントは、mallory のコードをそのまま受理し、alice のメモアプリを mallory のアカウントでログインさせてしまう
> - alice は気づかず、mallory のアカウントのまま、自分の秘密をメモに書いてしまう

<p align="center"><img src="images/atk2.drawio.svg" alt="攻撃者 mallory・被害者 alice・擬似クライアント・Keycloak の簡略シーケンス図。mallory が自分のアカウントでログインし、認可コード入りの callback URL を手に入れる。それを罠リンクにして alice に踏ませると、alice のブラウザが GET /callback?code=（mallory のコード）を擬似クライアントに届ける。擬似クライアントが POST /token を Keycloak に送る。段2（PKCE なし）は verifier を付けずに送り、アクセストークン（mallory 名義）が返り成功（○）。段3（PKCE あり）は被害者の code_verifier を付けて送るが、mallory の認可コードには code_challenge が結び付いていないので拒否（✕）。戦利品（段2）：被害者が、攻撃者の箱に自分のメモを書かされる。段3：PKCE があれば state 抜きでもここで止まる" width="620"></p>
<p align="center"><sub><b><i>図5：段2・段3。PKCE なしなら mallory 名義で通り、PKCE ありなら /token で止まる</i></b></sub></p>

擬似クライアントを「`state` なし・PKCE なし」で起動します。

```sh
ATTACK=csrf NO_STATE=1 PKCE=off make up
```

ここからは mallory の気持ちになってみます。まず欲しいのは、罠に仕込む使い捨ての認可コードです。ゾーンの手順1「mallory でログインしてコードを作る」から始めます。

<p align="center"><img src="images/ss-step2-01-zone.png" alt="メモ帳下部の攻撃者ゾーン（ログイン CSRF）。手順1『mallory でログインしてコードを作る』ボタンと、手順2『取ったコードで罠リンクを作る』フォーム" width="560"></p>
<p align="center"><sub><b><i>段2：攻撃者ゾーン（ログイン CSRF）。手順1でコードを作り、手順2で罠リンクにする</i></b></sub></p>

このボタンを踏んで mallory でログインすると、着いた先は `/callback` ……ですが、メモ帳は「心当たりのないコールバック」と門前払いしました。mallory はこのメモ帳の正規の「ログイン」を押していないので、pending が無いからです。

<p align="center"><img src="images/ss-step2-02-notice-referer.png" alt="擬似クライアントの門前払い画面。心当たりのないコールバック、拾った認可コード（未使用）とコピーボタン、その下に Referer 経由で攻撃者に渡った旨の赤い警告" width="560"></p>
<p align="center"><sub><b><i>段2：門前払い画面。受け取らないからこそ、未使用の認可コードが手に残る</i></b></sub></p>

ただし、この画面の URL を見ると、mallory の認可コードが `?code=…` の形でしっかり入っています。これを使います。擬似クライアントの「この認可コードで罠を作る」を踏むと、alice に踏ませる罠リンク（🎁 おとりページ）が自動で組み立てられるので、それをコピーしておきます。

あとは、SSO が混ざらないよう別ウィンドウ（シークレットウィンドウ）で、alice 側の気持ちになります。メモ帳で「ログイン」を押して Keycloak のログイン画面が出たところで止め（pending を立て）、そこで、さっきコピーしておいた URL をアドレスバーに貼って開きます（本来は、mallory から送られてきたリンクをうっかり踏む場面です）。すると `/callback` に mallory のコードが届き、`state` を見ない擬似クライアントは、何も疑わずに受理しました。

<p align="center"><img src="images/ss-step2-08-hijacked.png" alt="メモ帳のトップが「ログイン中：mallory」になり、alice が『私 alice のシークレットは / xxx ですわよ』と入力している" width="560"></p>
<p align="center"><sub><b><i>段2：alice のアプリが mallory 名義に。秘密を攻撃者の箱に書かされる</i></b></sub></p>

メモ帳の上が「ログイン中：**mallory**」。alice のアプリが、mallory のアカウントで開いてしまいました。この状態で alice がメモを書けば、中身は mallory の箱に入ります。自分のつもりで、攻撃者の引き出しに秘密を書かされる。これがログイン CSRF です。

### 段3：PKCE を足すと（`state` はなしのまま）

> **シナリオ**
> - 段2とまったく同じ操作。擬似クライアントの設定だけ「PKCE あり・`state` なし」に変える
> - alice が「ログイン」を押した時点で、alice の `code_verifier` が session に積まれている
> - mallory の認可コードには `code_challenge` が結び付いていないのに、alice のクライアントは `code_verifier` を送る。噛み合わず弾かれる（図は段2と同じ、`/token` を ✕ にしたほう）

擬似クライアントの PKCE だけ戻して、もう一度同じことをします。`state` は照合しないまま。

```sh
ATTACK=csrf NO_STATE=1 make up
```

段2とまったく同じ手順で、mallory のコードを alice に踏ませます。今度は alice が「ログイン」を押した時点で、alice の `code_verifier` が session に積まれています。擬似クライアントはそれを `/token` に添えて送りますが——

<p align="center"><img src="images/ss-step3-01-blocked.png" alt="擬似クライアントの画面。/token で止まりました、token endpoint returned 400 Bad Request、応答は invalid_grant / PKCE code verifier specified but challenge not present" width="560"></p>
<p align="center"><sub><b><i>段3：`state` を見ていなくても、PKCE が `/token` で止める（`challenge not present`）</i></b></sub></p>

`/token` で止まりました。`invalid_grant`、`PKCE code verifier specified but challenge not present`。alice のクライアントは verifier を出すのに、mallory の認可コードには `code_challenge` が結び付いていない。噛み合わないので、認可サーバーが断ります。`state` を一切見ていないのに、攻撃はここで止まる。段2で素通りした同じ操作が、PKCE を1つ足しただけで塞がりました。

`state` の仕事（戻りが自分のものか）を、PKCE が肩代わりしている格好です。

### 段4：`state` ありでも、盗んだコードは `/token` を通る

> **シナリオ**
> - alice が正規にログインする。アプリは `redirect_uri`・`state`・（段5なら）PKCE をちゃんと付けている
> - その認可コードが、クライアントに使われる前に漏れる（ログや Referer から）。認可コードは1回限りなので、未使用のうちに漏れるのが肝心
> - mallory は、その漏れた未使用コードを `/token` に直接投げる
> - （デモでは、未使用コードを手元に作るため、アプリのログインを通さず直接 authorize して門前払いさせている。段2で mallory にやらせたのと同じ仕掛け）

<p align="center"><img src="images/atk3.drawio.svg" alt="被害者 alice・攻撃者 mallory・Keycloak・MCP サーバー（alice のメモ）の簡略シーケンス図。alice が正規にログインして認可コードをもらう。その認可コードが、クライアントに使われる前に Referer やログから漏れ、mallory が未使用のまま拾う。mallory はその未使用コードで POST /token に送る（code_verifier は無い）。段4（PKCE なし）はアクセストークン（alice 名義）が返り成功（○）、段5（PKCE あり）は code_verifier が無く拒否（✕）。段4では、盗んだトークンで MCP サーバーの alice のメモを読む。戦利品（段4）：攻撃者が、被害者のメモを読み書きできる。段5：PKCE があれば、盗んだコードはトークンに換わらない" width="620"></p>
<p align="center"><sub><b><i>図6：段4・段5。盗んだコードは、PKCE なしなら alice 名義のトークンになり、PKCE ありなら /token で止まる</i></b></sub></p>

守りを `state` だけにして（PKCE は無し）、攻撃者ゾーンも③に切り替えます。

```sh
ATTACK=pkce PKCE=off make up
```

攻撃者ゾーンは③に変わり、「alice の未使用コードを作る」ボタンと、盗んだコードを `/token` へ送るフォームが出ます。

<p align="center"><img src="images/ss-step4-01-zone.png" alt="メモ帳下部の攻撃者ゾーン（③ 漏れたコードを /token へ）。手順1『alice の未使用コードを作る』ボタンと、手順2の盗んだ認可コードを貼るフォーム" width="560"></p>
<p align="center"><sub><b><i>段4：攻撃者ゾーン（③ 漏れたコードを /token へ）</i></b></sub></p>

まず「alice の未使用コードを作る」で、漏れた未使用コードを1枚ぶん用意します（本番なら、alice の正規ログインのコードが、使われる前に漏れた状況）。alice として直接ログインを始めると `/callback` で門前払いされ、コードが未使用のまま残る。段2で mallory にやらせたのと同じ仕掛けです。

そして、この門前払い画面を開いた時点で、もう漏れています。画面の URL には `code` が乗ったままで、擬似クライアントは `Referrer-Policy` をゆるめて（ブラウザの既定 `strict-origin-when-cross-origin` では `code` は漏れませんが、ここはわざと `unsafe-url` にしています）攻撃者ホストの画像を1枚踏ませているので、`Referer` に `/callback?code=…` が丸ごと乗って攻撃者に届きます。攻撃者は、自分のアクセスログを見るだけです。

この攻撃者の画像は、現実の解析・広告・CDN などサードパーティのビーコンの代役です。`code` を URL に乗せたページがゆるい `Referrer-Policy` でサブリソースを1つ読むだけで、その宛先に `code` は漏れます。それを一番短い形（1×1 画像）で代用しています。

<p align="center"><img src="images/ss-step4-03-collection-log.png" alt="攻撃者の収集ログ。拾った認可コードの表に、経路 referer の行が1つ。コピーと /token へ のボタンが並ぶ" width="560"></p>
<p align="center"><sub><b><i>段4：攻撃者の収集ログ。Referer で漏れた認可コードが並ぶ</i></b></sub></p>

門前払いしても、code は素通りで攻撃者のログに丸見え。守ったつもりで、一番大事なものが玄関から漏れています。あとは収集ログの「/token へ」を押すだけ。PKCE が無いので、盗んだコードはそのままトークンになり、alice のメモが読み上げられました。

<p align="center"><img src="images/ss-step4-04-loot.png" alt="攻撃者ページ。💀 攻撃者は alice の token を盗みました、の下に alice のメモ一覧が戦利品として並ぶ" width="560"></p>
<p align="center"><sub><b><i>段4：戦利品。盗んだコードがそのまま alice のトークンになった</i></b></sub></p>

この段は `state` 照合あり（完全一致・`state` あり）で動かしています。でも `state` は、盗まれた認可コードが `/token` に直接投げ込まれるこの筋には、何もできません。`state` が守るのは「戻ってきた callback が自分のものか」であって、「`/token` に来たのが本人か」ではないからです。ここを守るのが、次の PKCE です。

### 段5：`state` ＋ PKCE で、盗んだコードは止まる

> **シナリオ**
> - 段4と同じ。擬似クライアントの設定を「PKCE あり（S256）」にする
> - mallory は `code_verifier` を持っていないので、盗んだコードを `/token` に投げても弾かれる（上の図の `/token` を ✕ にしたほう）

擬似クライアントの PKCE を S256 に戻します。

```sh
ATTACK=pkce make up
```

段4と同じく、漏れた未使用コードを1枚作って `/token` に投げます。ただし今度は、そのコードに S256 の `code_challenge` が結び付いていて、`code_verifier` は alice のクライアントの中。攻撃者は持っていません。

<p align="center"><img src="images/ss-step5a-02-blocked.png" alt="攻撃者ページ。🛡 盗めなかった、/token は 400 Bad Request で断った。応答は invalid_grant / PKCE code verifier not specified" width="560"></p>
<p align="center"><sub><b><i>段5：盗んだコードも PKCE で止まる（`verifier not specified`）</i></b></sub></p>

`🛡 盗めなかった`。応答は `PKCE code verifier not specified`。盗んだコードがあっても、合言葉が出せなければ、認可サーバーは一歩も進めてくれません。段4で素通りした「盗んだコードを `/token` へ」が、PKCE で塞がりました。

### 段6：PKCE を、足掻いて破れるか（`plain` に落とす）

> **シナリオ**
> - 段5で素直には弾かれた。破る隙があるとすれば、攻撃者の腕ではなく、クライアント側の設計ミス
> - もし擬似クライアントの開発者が PKCE を `plain` で設定していたら、S256 の守りは消える。`plain` だと `code_challenge ＝ code_verifier` で、漏れた `code_challenge` がそのまま合言葉になる
> - 攻撃者は、漏れた `code_challenge` を verifier として `/token` に添えれば通せてしまう
> - 止めるのは認可サーバー。Keycloak を PKCE 必須（S256 のみ）にすれば、`plain` は入口で断られる

`plain` は、PKCE の `code_challenge_method` のもう一方の値です（`S256` と並ぶ標準の選択肢で、デモ独自ではありません）。`S256` がハッシュして送るのに対し、`plain` はハッシュせずそのまま送ります。つまり `code_challenge ＝ code_verifier` になります。

<p align="center"><img src="images/atk4.drawio.svg" alt="攻撃者 mallory・Keycloak の簡略シーケンス図。前提：擬似クライアントが plain 設定で code_challenge＝code_verifier、alice のログインの code_challenge と認可コードがログや Referer から漏れていて、攻撃者は verifier を手に入れている。mallory が POST /token（盗んだコード ＋ verifier）を送ると、alt で分岐する。plain を許す（S256 必須なし）なら、アクセストークン（alice 名義）が返り成立（○）。S256 必須なら、plain 不可で拒否（✕）。戦利品：plain だと見えた challenge がそのまま合言葉になり盗んだコードが通る、S256 必須なら challenge から verifier に戻せず止まる" width="560"></p>
<p align="center"><sub><b><i>図7：段6。`plain` だと見えた `code_challenge` が合言葉になって通り、S256 必須なら入口で止まる</i></b></sub></p>

では、その設計ミス（クライアントが `plain` で設定されていた場合）を試します。

```sh
ATTACK=pkce PKCE=plain make up
```

`plain` だと `code_challenge ＝ code_verifier` です。段4では `code` が `/callback` の Referer から漏れましたが、`code_challenge` が乗るのは別の場所——`/auth` のリクエスト（ログイン画面の URL、履歴、プロキシや認可サーバーのアクセスログ）です。`/auth` が見える攻撃者なら、両方そろう。デモではこの「challenge も漏れた」を、pixel に固定値を付けて再現しています。攻撃者の収集ログを開くと、拾ったコードの隣に「合言葉（漏れた challenge）」が並んでいました。

<p align="center"><img src="images/ss-step6-01-collection-plain.png" alt="攻撃者の収集ログ。plain の行に、拾った認可コードと『合言葉（漏れた challenge）』が並び、コピーと /token へ のボタンがある" width="560"></p>
<p align="center"><sub><b><i>段6：収集ログ。`plain` だと、`code` の隣に合言葉（漏れた `code_challenge`）まで並ぶ</i></b></sub></p>

段5（S256）のときは、この合言葉の欄は「—」でした。`code_challenge` はハッシュで、漏れても `code_verifier` には戻せないからです。でも `plain` は、見えた `code_challenge` がそのまま verifier。行の「/token へ」は、コードと合言葉の両方を `/token` に載せます。押すと——通りました。

<p align="center"><img src="images/ss-step6-02-loot.png" alt="攻撃者ページ。💀 攻撃者は alice の token を盗みました、の下に alice のメモ一覧が戦利品として並ぶ" width="560"></p>
<p align="center"><sub><b><i>段6：戦利品。`plain` なので、見えた合言葉で盗んだコードが通った</i></b></sub></p>

見えている合言葉を、そのまま出すだけ。`plain` の合言葉は `code_challenge` そのものなので、`/auth` のログや履歴に平文で残ります。そこが見える攻撃者には、`plain` は PKCE をやっている顔をして、ほとんど何も守っていない。`code_challenge` をハッシュ（S256）にして、見えても `code_verifier` に戻せなくして、はじめて PKCE は守りになります。

これを止めるのは、クライアントではなく認可サーバーです。Keycloak を PKCE 必須（S256 のみ）にします。

```sh
PKCE_REQUIRED=1 make kc
```

すると `plain` のログインは、入口の `/auth` で断られます。S256 なら、たとえ `code_challenge` が見えても、そこから `code_verifier` には戻せません（ハッシュは戻せない）。足掻きは、ここで封じられます。

<p align="center"><img src="images/ss-step6-03-required-blocked.png" alt="擬似クライアントの画面。認可サーバーがエラーを返しました、invalid_request：Invalid parameter: code challenge method is not matching the configured one" width="560"></p>
<p align="center"><sub><b><i>段6：Keycloak を S256 必須にすると、`plain` は入口で断られる</i></b></sub></p>

ちなみに S256 必須にすると、攻撃者の `plain` 足掻きだけでなく、`plain` を使う正規のログインも同じく入口で断られます。だから本当の直しは「認可サーバーを S256 必須にしたうえで、クライアントも `plain` をやめて S256 にする」。両方そろって初めて、攻撃は閉じて正規ログインは通ります。

### 答え合わせ

1つずつ外して、通した結果を並べます。`'` 付きは、同じ段でツマミだけ変えたもの（たとえば 6 と 6' は、認可サーバーの PKCE 必須を切り替えただけ）です。

| 段 | 守り | 攻撃 | 結果 |
|---|---|---|---|
| 1 | `redirect_uri` ワイルドカードにゆるめる | 行き先を攻撃者に差し替え | 💀 別ホストまで通り、認可コードが攻撃者に届く |
| 2 | なし（`state` も PKCE も無し） | ログイン CSRF | 💀 alice のアプリが mallory 名義に。秘密を攻撃者の箱に書かされる |
| 3 | PKCE（`state` なし） | 2 と同じ | 🛡 `PKCE code verifier specified but challenge not present` |
| 4 | `state`（PKCE なし） | 盗んだ未使用コードを `/token` へ | 💀 `state` は守らない。alice のメモが読まれる |
| 5 | `state` ＋ PKCE（S256） | 4 と同じ | 🛡 `PKCE code verifier not specified` |
| 6 | `state` ＋ PKCE（クライアントが `plain`） | `plain` の合言葉（漏れた challenge）を添える | 💀 見えた合言葉で通る |
| 6' | 6 に加え、認可サーバーで PKCE 必須 | 6 と同じ | 🛡 `plain` が入口で断られる |

段2と段3を見比べると、`state` の仕事は PKCE が肩代わりできました。でも段4と段5を見比べると、逆はできません。PKCE が守る「`/token` に来たのが本人か」を、`state` は守れない。似ているようで、守る場所が違います。

もう一つ、地味に大事なのが段4→段6。PKCE が効くかは、クライアントの実装次第で変わります。最終的に安心なのは、**認可サーバー側で PKCE を必須にすること**でした。

MCP の仕様で PKCE の MUST がクライアント側に多く並び、認可サーバーには「OAuth 2.1 を実装せよ」とだけ書いてあったのを思い出します。そのぶんの重みが、`PKCE_REQUIRED` の1行に乗っていたわけです。

## 感想

PKCE しか勝たん、という題で書き始めましたが、試してみると、PKCE 単体が偉いというより「**認可サーバーが PKCE を必須にして初めて閉じる**」のが腹に落ちました。クライアントが PKCE をやっても、`plain` のような実装次第で破れてしまう。守りは、受け取る側（認可サーバー）が強制して、はじめて完成します。

`state` も PKCE も、正直わかってるつもりでした。でも、自分でアプリを作って1つずつ壊してみると、はじめて頭にたたみ込まれる。知っているのと、手を動かして確かめたのは、別物でした。

あと、攻撃をわざと成立させるのが、地味に大変でした。認可コードの寿命や1回限りの消費で何度も弾かれて、「攻める側」を再現するほうがよっぽど手間だったりします。

## 次回

<!-- TODO -->
