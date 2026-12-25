---
title: 自作した MCP gateway を AWS に立てて、claude[.]ai から呼ぶ（総集編）
tags: MCP AWS ECS OpenTelemetry 認可
---

## 今日の問い

ここまで、MCP の認可を1つずつ組み立ててきました。認可サーバーの場所を教える案内、トークンの検証、tool 単位の認可、相手宛てのトークンへの交換、複数の MCP サーバーの集約。[Day 20](https://qiita.com/kou1046/items/58d18afafb26df01ac4c) で、これらを1台の MCP gateway に寄せました。

[前回（Day 22）](https://qiita.com/kou1046/items/e2633be34cd3edd99dfe)では、これを AWS でどう組むかを、構成図に落としました。描いただけで、まだ立ててはいません。

今回は、総集編です。これまでの部品をぜんぶ載せた gateway を、実際に AWS に立てます。立てたら、claude.ai にコネクターとして登録して、チャットから tool を呼んでみます。ついでに、1回の呼び出しが gateway の中をどう通るのかを、トレースで追います。

**ここまで作ってきた MCP gateway は、AWS に立てれば、claude.ai から本当に呼べるのでしょうか。**

## TL;DR

- 手元の docker で組んだ MCP gateway は、ほぼそのまま AWS に載る。claude.ai のチャットからも呼べた。
- ただし、Cognito の token exchange は `aud` を付け替えるだけの交換ができない。マネージドに載せ替えるなら、ここは作り直しになる。
- 検証・認可・交換は、ぜんぶ MCP gateway が引き受ける。その様子を、今回はトレースで追った。

## 今回やること

やることは、3つです。

1. 前回の構成を、そのまま AWS に立てる。
2. claude.ai にコネクターとして登録して、チャットから tool を呼ぶ。
3. 1回の呼び出しが MCP gateway の中をどう通ったかを、トレースで追う。

1 と 2 は、これまでの回でやってきたことの組み合わせです。もう1つ、結果をわかりやすくするために、トレースという仕組みを導入します。

### トレースとは

仕様：[OpenTelemetry のトレース](https://opentelemetry.io/docs/concepts/signals/traces/) ／ [Envoy の OpenTelemetry トレーサー](https://www.envoyproxy.io/docs/envoy/latest/api-v3/config/trace/v3/opentelemetry.proto)

これまでは、各部品のログを突き合わせて、リクエストを追っていました。部品が増えると、これがつらくなります。

トレースは、1回のリクエストが、どの部品をどの順に通ったかを、1枚の図で見せてくれる仕組みです。

部品は、自分がした仕事を1つずつ記録します。この記録を、span と呼びます。トークンの検証で1つ、認可の問い合わせで1つ、という具合です。1回のリクエストぶんの span をまとめたものが、トレースです。

別々の部品が出した span を、同じ1回のものだと見分けるには、目印が要ります。そこで、最初の部品がトレースの ID を決めて、後ろの部品へ `traceparent` というヘッダーで引き継ぎます。今回は、入口の Envoy がこの役です。

<p align="center"><img src="images/trace-architecture.drawio.svg" alt="Day 22 の全体構成をベースに、OTel コレクター（ECS）と Honeycomb を足した図。OTel に繋ぐ部分（Envoy・翻訳アダプタ・集約サーバー・MCP サーバー A・B・コレクター・Honeycomb・span の点線・OTLP）だけを濃く、ほかは薄くしている。各部品が span をコレクターへ送り、コレクターが OTLP でまとめて Honeycomb へ送る（外向きは NAT 経由）。" width="540"></p>
<p align="center"><b><i>図：トレースの配線。span はコレクター経由で Honeycomb へ</i></b></p>

各部品は、span を OTel コレクターへ送ります。コレクターは、それをまとめて Honeycomb へ送ります。Honeycomb は、トレースを図にして見せてくれるサービスです。

span には、好きな情報を添えられます。これを属性と呼びます。今回は、自作の部品に次の属性を載せます。

| 部品 | span | 載せる属性 |
| --- | --- | --- |
| アダプタ | `IsAuthorized` | 利用者（`mcp.user`）、tool の名前（`mcp.tool`）、答え（`mcp.decision`） |
| 集約サーバー | `token exchange` | 交換の前後の `aud`（`oauth.before_aud` ／ `oauth.after_aud`）、キャッシュから返したか（`oauth.cache_hit`） |
| 集約サーバー | `tools/call` | 振り分け先（`mcp.backend`）、tool の名前（`mcp.tool`） |
| MCP サーバー | `verify` | 受け取ったトークンの `aud`（`mcp.aud`）と `sub`（`mcp.sub`） |

トークンそのものは、属性に載せません。

使い方は、こうです。claude.ai から tool を呼んだあとに、Honeycomb でその1回のトレースを開きます。span を上から順に読めば、どの部品が、何を受け取って、どう答えたかがわかります。

今回は、これを答え合わせに使います。通ったリクエストでは、トークンの `aud` が部品ごとにどう変わったかを、属性で追います。通らなかったリクエストでは、どの span で止まったかを見ます。

## 作ってみる

### 作るもの

構成は、前回の図をそのまま立てます。足すのは、トレースを集める部品だけです。

<p align="center"><img src="images/ecs-architecture.drawio.svg" alt="（Day 22 再掲）AWS で手組みした MCP gateway の全体構成。VPC の中の public / private subnet に、クライアント（Alice・Bob）→ ALB → ECS の MCP gateway（検証/PEP・翻訳アダプタ・集約サーバー）→ private subnet の MCP サーバー A・B。右に AWS Verified Permissions（PDP）と Cognito（認可サーバー）。自作は赤、マネージドは AWS 公式アイコン。" width="520"></p>
<p align="center"><b><i>図：（Day 22 再掲）MCP gateway の全体構成</i></b></p>

- ALB：入口。claude.ai からの HTTPS を受けて、Envoy へ流す。
- Envoy：トークンの検証（`jwt_authn`）と、認可の問い合わせ（`ext_authz`）。
- アダプタ：`ext_authz` を受けて、Verified Permissions の `IsAuthorized` に訳す。今回、新しく書くもの。
- 集約サーバー：2台の MCP サーバーの tool を1つの一覧にまとめ、Cognito で相手宛てのトークンに交換する。
- MCP サーバー A：ノートのサーバー。tool は `list_notes` と `read_note`。自分宛て（`aud=mcp-a`）のトークンだけを受け付ける。
- MCP サーバー B：タスクのサーバー。tool は `list_tasks` と `add_task`。自分宛て（`aud=mcp-b`）のトークンだけを受け付ける。
- Cognito：ログイン、クライアントの登録、トークンの発行と交換。
- Verified Permissions：tool を呼んでいいかを決める。
- コレクター：各部品からトレースを受けて、Honeycomb へ送る。今回足すもの。

ユーザーは alice と bob の2人です。alice には4つの tool をすべて許します。bob には、タスクを足す `b__add_task` だけを許しません。残りの3つ、ノートの2つと `b__list_tasks` は許します。

今回は AWS に立てるので、お金がかかります。とはいえ、IaC でまとめて立てて、まとめて壊せるようにするので、試し終わったらすぐ消せば、ほとんどかからないはずです。まる1日動かしっぱなしにしても、1,000円未満に収まる見込みです。

### 公開する

AWS のリソースは、Terraform で立てます。`make apply` ひとつで、ネットワーク、ECS の6サービス、Cognito、Verified Permissions、それに後述のスコープを足す Lambda まで、ひととおり立ちます。初回は ACM の証明書の検証待ちなどで、数分かかりました。

入口の URL には、独自ドメインを使います。[Day 10](https://qiita.com/kou1046/items/e510a49470bbe8616261) で使った Cloudflare のドメインにレコードを足して、ALB に向けました。

### 実際に作ったもの

- https://github.com/kou1046/advent2026-mcp-authz/tree/main/days/12-23-deploy-mcp-gateway

前提として、次が要ります。

- AWS アカウント
- Cloudflare に載せた独自ドメイン（入口の URL に使う）
- Honeycomb の ingest キー（トレースの送り先）

揃っていれば、だいたいこの2つで立って、繋がります。

```sh
make apply    # インフラ一式（VPC・ECS・Cognito・Verified Permissions・Lambda）
make deploy   # 各サービスをビルドして ECS に反映
```

細かい手順は、リポジトリの README を見てください。

## 繋いでみる

### claude.ai に登録する

仕様：[カスタムコネクター（リモート MCP）](https://claude.com/docs/connectors/custom/remote-mcp)

クライアントの登録は、静的登録です（[Day 11](https://qiita.com/kou1046/items/10a8d9c818b1e66f02c4)）。Cognito にアプリクライアントを作り、コールバックの URL に claude.ai のもの（`https://claude.ai/api/mcp/auth_callback`）を入れておきます。

claude.ai の側では、コネクターの追加の画面で、gateway の URL と、クライアント ID・シークレットを入れます。URL を入れた時点で「OAuth 検出済み」と出るので、`/.well-known` の案内はちゃんと拾えています。

<p align="center"><img src="images/connect-add.png" alt="claude.ai のカスタムコネクタ追加ダイアログ。サーバー URL に gateway の URL、名前、サインイン方法 OAuth（検出済み）、独自の OAuth クライアントとしてクライアント ID とシークレットを入力している。" width="520"></p>
<p align="center"><i>コネクターの追加</i></p>

接続を押すと、Cognito のログイン画面が開きます。ここで alice としてログインします。

<p align="center"><img src="images/connect-login.png" alt="Cognito の Managed Login のサインイン画面。Username に alice、Password が入力済み。" width="380"></p>
<p align="center"><i>Cognito のログイン（alice）</i></p>

戻ると、コネクターが「接続済み」になって、tool が4つ並びました。`a__list_notes`・`a__read_note`・`b__list_tasks`・`b__add_task`。2台の MCP サーバーの tool が、`a__` と `b__` の接頭辞つきで1つの一覧にまとまっています。おお、本当に並びました。

<p align="center"><img src="images/connect-tools.png" alt="claude.ai のコネクター一覧。Iwachan MCP が接続済み。ツールとして a__list_notes、a__read_note、b__add_task、b__list_tasks の4つが表示されている。" width="640"></p>
<p align="center"><i>接続済み。tool が4つ並ぶ</i></p>

チャットから、ノート一覧とタスク一覧を頼んでみます。

<p align="center"><img src="images/connect-chat.png" alt="claude.ai のチャット。Iwachan MCP の A list notes と B list tasks を使い、ノート2件とタスク3件が表で返っている。" width="560"></p>
<p align="center"><i>チャットから呼んだ結果</i></p>

ノートは A のサーバー、タスクは B のサーバーから返っています。1回の頼みで、裏では2台に振り分けて、それぞれ相手宛てのトークンに交換して、結果を1つにまとめている。ここまでが、これまで積み上げてきたものです。

ただ、ここに辿り着くまでに、何度か弾かれました。素直には繋がってくれません。

### 繋がるまでの関門

細かい詰まりはいくつもありましたが、一番大きかった関門は、トークンの交換です。

ログインまで通ったあと、`tools/list` は `200` を返すのに、中身は `exchange failed` でした。

Day 20 の自作 issuer では、`aud` を `mcp-a` に書き換えて署名し直すだけでした。Cognito の token exchange は、そうは動きません。できるのはダウンスコープだけです。新しいトークンのスコープは、元のトークンが持っている範囲からしか選べません。

ところが、gateway 宛てのトークンには、`mcp-a/invoke` のスコープを載せられません。別の resource server のスコープを混ぜると、認可の時点で `invalid_target` で弾かれます。持っていないスコープは、交換でも要求できない。詰みです。

抜け道は、Cognito の [Pre-Token-Generation トリガー](https://docs.aws.amazon.com/cognito/latest/developerguide/user-pool-lambda-pre-token-generation.html)でした。トークンを作る瞬間に、Lambda で `mcp-a/invoke` と `mcp-b/invoke` のスコープを足します。

<p align="center"><img src="images/pretoken-flow-aws-blog.png" alt="Pre token generation トリガーの流れ。1. アプリが Cognito のユーザープールで認証する。2. Cognito が Lambda トリガーを呼ぶ。3. Lambda がトークンをカスタマイズする。4. Cognito がカスタマイズ済みのトークンを発行する。" width="560"></p>
<p align="center"><i>Pre-Token-Generation トリガーの流れ。出典：<a href="https://aws.amazon.com/blogs/security/how-to-customize-access-tokens-in-amazon-cognito-user-pools/">AWS Security Blog</a></i></p>

これで、集約サーバーが `mcp-a` 宛てのトークンへ交換できるようになりました。

自作だと1行だったのに。

あとから[公式ドキュメント](https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-user-pools-token-exchange.html)を読み直したら、スコープは元のトークンが持つ範囲に限る、としっかり書いてありました。先に仕様を読んでおけばよかったです。

### トレースで通信の流れを確認してみる

claude.ai から `a__read_note` を呼んだ1回を、Honeycomb のトレースで追います。

<p align="center"><img src="images/connect-trace.png" alt="Honeycomb のトレースの画面。ingress（envoy）の下に、JWT Remote PubKey Fetch（envoy）、async adapter egress（envoy）→ IsAuthorized（adapter）、tools/call（aggregator）→ token exchange（aggregator）と verify（mcp-a）→ tools/call（mcp-a）が1本にぶら下がっている。" width="760"></p>
<p align="center"><i>1本のトレース：envoy → adapter → aggregator → mcp-a</i></p>

上から順に、こう読めます。

- 入口の `envoy` が、トークンを検証して（`aud=gateway`）、`ext_authz` でアダプタに問い合わせる。
- `adapter` の `IsAuthorized` が、`mcp.user=alice`・`mcp.tool=a__read_note`・`mcp.decision=ALLOW` を残して、通す。
- `aggregator` の `tools/call` が、`mcp.backend=a` に振り分ける。
- その下の `token exchange` が、`oauth.before_aud=gateway` から `oauth.after_aud=mcp-a` へ付け替える。`aud` が変わる瞬間が、1つの span になっています。
- `mcp-a` の `verify` が、受け取ったトークンを見て `mcp.aud=mcp-a`。自分宛てだったので、通す。

span の長さを見ると、`token exchange` が 434ms のうち 324ms を占めています。交換は Cognito への往復なので、ここが重い。集約サーバーはこれをキャッシュしていて、同じ相手への次の呼び出しでは `oauth.cache_hit` が立ち、交換を省きます。

### bob の b__add_task

次は、通らない方です。bob には、タスクを足す `b__add_task` を許していません。claude.ai のコネクターを bob でつなぎ直して、チャットから `b__add_task` を頼むと、`403` で弾かれます。返ってくるのは `denied by policy: DENY`。

トレースで見ると、止まる場所がはっきりします。`envoy` の検証は通り、`adapter` の `IsAuthorized` まで行って、そこで `mcp.decision=DENY`。この先の `aggregator` や `mcp-b` の span は、ありません。tool に触る前、認可の問い合わせで止まったのが、そのまま見えます。

<p align="center"><img src="images/bob-denied-trace.png" alt="Honeycomb のトレースの画面（bob の b__add_task）。ingress（envoy, 403）の下に JWT Remote PubKey Fetch（envoy, 200）と async adapter egress（envoy, 403, ext_authz=Forbidden）、その下に IsAuthorized（adapter）だけ。aggregator や mcp の span は無い。" width="760"></p>
<p align="center"><i>bob は IsAuthorized（adapter）で止まる</i></p>

alice のトレースと並べると、通る／止まるの差が、そのまま span の数の差になります。

いっぽう bob でも、タスクを読む `b__list_tasks` は通ります。tool 単位で、きちんと分かれていました。

## 感想

本番でも使われている AWS の上で、実際に呼べる MCP サーバーを立てられました。しかも、MCP gateway というナウい構成です。ここまで来られて、よかったです。

びっくりしたのは、Cognito の token exchange です。

MCP での token exchange は、`aud` を付け替えて、token passthrough を避けるのが主な使い道だと思っていました。[Day 14](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) でも、その形を確かめています。

ところが、Cognito が対応しているのはダウンスコープだけで、素朴な `aud` の付け替えはできませんでした。フルマネージドのサービスがここに対応していないのは、ちょっと予想外です。名前は token exchange でも、やれることは別物でした。

docker の中で机上で組んでいたものを、AWS で組み立てられたのも嬉しいです。2台の MCP サーバーの tool は、1つの一覧にまとまって claude.ai に並びました。通信も MCP gateway に集まるので、MCP gateway さえ見れば、全体の流れが追えます。MCP gateway の旨味が、ちゃんと出ています。

## 次回

次回は、シリーズの振り返りです。

## 参考文献

- [RFC 8693: OAuth 2.0 Token Exchange](https://www.rfc-editor.org/rfc/rfc8693.html)
- [RFC 8707: Resource Indicators for OAuth 2.0](https://www.rfc-editor.org/rfc/rfc8707.html)
- MCP 仕様：[Authorization](https://modelcontextprotocol.io/specification/2025-06-18/basic/authorization)
- Envoy：[jwt_authn](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/jwt_authn_filter) ／ [ext_authz](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/ext_authz_filter) ／ [OpenTelemetry トレーサー](https://www.envoyproxy.io/docs/envoy/latest/api-v3/config/trace/v3/opentelemetry.proto)
- Amazon Cognito：[token exchange](https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-user-pools-token-exchange.html) ／ [resource server](https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-user-pools-define-resource-servers.html) ／ [Pre-Token-Generation トリガー](https://docs.aws.amazon.com/cognito/latest/developerguide/user-pool-lambda-pre-token-generation.html) ／ [アクセストークンのカスタマイズ（AWS Security Blog）](https://aws.amazon.com/blogs/security/how-to-customize-access-tokens-in-amazon-cognito-user-pools/)
- Amazon Verified Permissions：[認可の実装](https://docs.aws.amazon.com/verifiedpermissions/latest/userguide/authorization.html)
- OpenTelemetry：[トレース](https://opentelemetry.io/docs/concepts/signals/traces/) ／ [Collector](https://opentelemetry.io/docs/collector/) ／ [文脈の伝播](https://opentelemetry.io/docs/concepts/context-propagation/)
- Honeycomb：[OpenTelemetry のデータを受ける](https://docs.honeycomb.io/send-data/opentelemetry/collector)
- 本シリーズ：[Day 10 独自ドメイン](https://qiita.com/kou1046/items/e510a49470bbe8616261) ／ [Day 11 静的登録](https://qiita.com/kou1046/items/10a8d9c818b1e66f02c4) ／ [Day 14 token exchange](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) ／ [Day 20 MCP gateway を自作する](https://qiita.com/kou1046/items/58d18afafb26df01ac4c) ／ [Day 21 AgentCore Gateway の用語、多すぎ…？](https://qiita.com/kou1046/items/f24233b4fd72b2fa1fe8) ／ [Day 22 MCP gateway を AWS で自前で組む](https://qiita.com/kou1046/items/e2633be34cd3edd99dfe)
