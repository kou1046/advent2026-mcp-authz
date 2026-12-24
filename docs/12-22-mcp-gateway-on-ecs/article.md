---
title: MCP gateway を AWS 上に自前で組む構成を考えてみる
tags: MCP AWS ECS Cognito 認可
---

## 今日の問い

MCP gateway は、クライアントと MCP サーバーのあいだに立つ proxy です。[Day 20](https://qiita.com/kou1046/items/58d18afafb26df01ac4c) では、これを Envoy と自作のサーバーで組みました。

[Day 21](https://qiita.com/kou1046/items/f24233b4fd72b2fa1fe8) では、これを AWS で動かす道を2つ並べました。コンテナのまま載せる手組みと、AgentCore に任せる道です。ただ、手組みのほうは「ECS に載せる」と言っただけで、具体的な構成までは描いていません。

**MCP gateway を AWS で手組みするなら、ALB・ECS・Cognito・Verified Permissions を、どう組み合わせればいいのでしょうか。**

## TL;DR

- MCP gateway の仕事（検証・認可・集約・交換）を、ALB・ECS・Cognito・Verified Permissions で組む構成を考えてみた。あくまで一例。
- マネージドに任せられるのは、トークンの発行と交換、認可の判断。MCP を話す集約サーバーと、間を繋ぐアダプタは自作になる。

## おさらい：gateway の部品

[Day 20](https://qiita.com/kou1046/items/58d18afafb26df01ac4c) の gateway は、次の部品でできていました。

- Envoy：入口。トークンの検証（`jwt_authn`）と、PDP に聞いて止める係（`ext_authz`）。
- PDP：tool を呼んでいいかを決める。
- 集約サーバー：2台の MCP サーバーの tool を1つの一覧にまとめ、相手宛てのトークンに交換する。
- MCP サーバー A・B：それぞれ、自分宛て（`aud=mcp-a` / `aud=mcp-b`）のトークンだけを受け付ける。
- issuer：トークンを発行する認可サーバー。交換の口も持つ。

<p align="center"><img src="images/day20-final-topology.drawio.svg" alt="（Day 20 再掲）gateway の構成。クライアント → Envoy（検証・PEP）→ 集約サーバー（集約・token exchange）→ MCP サーバー A・B。脇に issuer と PDP。" width="500"></p>
<p align="center"><b><i>図1：（Day 20 再掲）gateway の構成。Envoy・集約サーバー・issuer・PDP・MCP サーバー</i></b></p>

[Day 21](https://qiita.com/kou1046/items/f24233b4fd72b2fa1fe8) の仕分けでは、このうち issuer・交換・PDP は AWS のマネージドに任せられて、Envoy と集約サーバーは自作する、でした。

## 要件

構成を考える前に、満たしたいことを並べておきます。

### 機能要件

- クライアントが叩く入口は1つ。MCP サーバー A・B の tool が、1つの一覧に見える。
- gateway 宛て（`aud=gateway`）のトークンを持つリクエストだけを通す。
- tool を呼んでいいかは、tool ごとに PDP が決める。
- MCP サーバーには、相手宛て（`aud=mcp-a` / `aud=mcp-b`）に交換したトークンを渡す。MCP サーバーは、自分宛てのトークンだけを受け付ける。
- トークンは、ログインしたユーザーと、登録されたクライアントにだけ出す。
- クライアントの登録方式は、静的登録（[Day 11](https://qiita.com/kou1046/items/10a8d9c818b1e66f02c4)）。

### 非機能要件

- 外から叩けるのは入口だけ。Envoy も、その後ろの部品も、直接は叩けない。
- マネージドに任せられる部品は任せる（Day 21 の仕分けのまま）。

## 全体構成

細かい話の前に、全体の構成図です。

<p align="center"><img src="images/ecs-architecture.drawio.svg" alt="AWS で手組みした MCP gateway の全体構成（上から下）。クライアント → ALB → 点線枠 ECS の中の Envoy（検証・PEP）とアダプタ（自作）と集約サーバー（集約・token exchange）→ MCP サーバー A・B。右に Verified Permissions（PDP）と Cognito（認可サーバー）。点線で判定・IsAuthorized・交換・ログイン。自作は赤、マネージドは AWS 公式アイコン。" width="520"></p>
<p align="center"><b><i>図2：AWS で手組みした MCP gateway の全体構成。このあと、部品をリクエストの通る順に見ていく</i></b></p>

このあと、図の部品を、リクエストが通る順に見ていきます。まずは土台の ECS と入口、ネットワーク。そこから、トークンの発行、検証、認可、集約と交換です。

## 実行基盤：ECS

仕様：[Amazon ECS](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/Welcome.html)

自作の部品は、ECS に載せます。Envoy、アダプタ（認可の節で出てきます）、集約サーバー、MCP サーバー A・B の5つです。どれもコンテナなので、そのまま動かせる ECS が素直です。

部品ごとに、別々のサービスとして載せます。あとで、誰が誰を呼べるかを部品ごとに絞るためです。サービス同士は、名前で呼び合えます。

<p align="center"><img src="images/ecs-hl-ecs.drawio.svg" alt="図2のうち、ECS の枠と中の Envoy・アダプタ・集約サーバーだけを濃くした図。ほかは薄い。" width="510"></p>
<p align="center"><b><i>図3：ECS に載せるのは、Envoy・アダプタ・集約サーバーの3つ（濃い所）</i></b></p>

## 入口：ALB

仕様：[Application Load Balancer](https://docs.aws.amazon.com/elasticloadbalancing/latest/application/introduction.html)

入口は、ALB にします。ECS の前に置く入口としては、これが定番です。

クライアントからの HTTPS を受けて、Envoy のタスクへ流します。外から見えるのは ALB だけで、Envoy も、その後ろの部品も、直接は叩けません。

ALB の仕事は、ここでは受けて流すだけです。トークンの中身は見ません。確かめるのは、次の Envoy です。

本番で外に晒すなら、ALB には AWS WAF も付けます。レート制限や、既知の攻撃パターンの遮断が仕事です。ただ、誰が何をしていいかは決めません。

<p align="center"><img src="images/ecs-hl-alb.drawio.svg" alt="図2のうち、クライアント → Internet Gateway → ALB → Envoy の入口経路を濃くした図。ほかは薄い。" width="510"></p>
<p align="center"><b><i>図4：入口。クライアントは ALB を叩き、ALB が ECS の Envoy へ流す</i></b></p>

## ネットワーク：サブネットとセキュリティグループ

仕様：[NAT ゲートウェイ](https://docs.aws.amazon.com/vpc/latest/userguide/vpc-nat-gateway.html)

要件の「外から叩けるのは入口だけ」は、サブネットの分け方で満たします。

- パブリックなサブネット：ALB と NAT ゲートウェイを置く。
- プライベートなサブネット：ECS のタスクを、全部こちらに置く。

入ってくる道は、ALB の1本だけです。

NAT ゲートウェイを置くのは、出ていく道が要るからです。タスクは、Cognito に公開鍵を取りに行き、交換を頼み、Verified Permissions を呼びます。どれも外向きの通信で、プライベートなサブネットからは、そのままでは出られません。

ただ、サブネットを分けただけでは、プライベートなサブネットの中は、誰でも誰にでも話しかけられます。なので、部品ごとにセキュリティグループを分けて、受け付ける相手を絞ります。

基本の形は1つです。外に開けるのは ALB だけ。ほかは、呼んでくる相手のセキュリティグループを送信元に指定して、そこからだけ受け付けます。

- ALB：インターネットから。
- Envoy：ALB のセキュリティグループからだけ。
- アダプタと集約サーバー：Envoy のセキュリティグループからだけ。
- MCP サーバー A・B：集約サーバーのセキュリティグループからだけ。

<p align="center"><img src="images/ecs-hl-network.drawio.svg" alt="VPC の中の配置。パブリックなサブネットに ALB と NAT ゲートウェイ、プライベートなサブネットに ECS のタスク。各部品は自分の Security group を持ち、インバウンドは source 元の SG だけを許可する（入口の ALB だけはインターネットから）。" width="520"></p>
<p align="center"><b><i>図5：VPC とサブネット。各部品は自分の Security group を持ち、許可するのは source 元の SG だけ（入口の ALB だけはインターネットから）</i></b></p>

## issuer と登録：Cognito

仕様：[アプリクライアント](https://docs.aws.amazon.com/cognito/latest/developerguide/user-pool-settings-client-apps.html) ／ [dynamic client registration](https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-user-pools-dynamic-client-registration.html) ／ [resource server](https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-user-pools-define-resource-servers.html)

issuer は、Amazon Cognito のユーザープールに任せるのがよさそうです。今回要るものが、1つで揃います。ログイン、クライアントの登録、`aud` の指定、それに後で出てくる token exchange まで、ここが持ちます。

クライアントの登録は、要件どおり静的登録です。ユーザープールにアプリクライアントを作り、発行されたクライアント ID を MCP クライアントに設定します（[Day 11](https://qiita.com/kou1046/items/10a8d9c818b1e66f02c4) と同じ形）。

ちなみに、dynamic client registration（[Day 12](https://qiita.com/kou1046/items/79512439bb847d7b16b8)）にも対応していて、ドキュメントには MCP クライアント向けの手順まで載っていました。

トークンの宛先は、resource server で決めます。gateway を resource server として登録しておき、クライアントが認可リクエストの `resource` パラメータ（RFC 8707）で指定すると、Cognito はその値を `aud` に入れます。

なお、トークンを持たずに来たクライアントに認可サーバーの場所を教える案内（メタデータ）は、gateway の側で配ります。

<p align="center"><img src="images/ecs-hl-cognito.drawio.svg" alt="図2のうち、Cognito（認可サーバー）と、クライアントからのログインを濃くした図。ほかは薄い。" width="510"></p>
<p align="center"><b><i>図6：issuer と登録。トークンの発行も登録も、Cognito が持つ</i></b></p>

## 検証：Envoy

仕様：[Envoy の jwt_authn](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/jwt_authn_filter) ／ [ALB の JWT の検証](https://docs.aws.amazon.com/elasticloadbalancing/latest/application/listener-verify-jwt.html)

検証は、Envoy の `jwt_authn` に任せます。[Day 18](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d) で、検証をアプリから Envoy に剥がしました。その形です。

設定するのは3つです。issuer は Cognito のユーザープール。公開鍵は Cognito の JWKS から取る。確かめる `aud` は gateway。検証を通ったトークンの `sub` は、ヘッダー（`x-mcp-user`）に載せて後ろへ渡します。

ところで、ALB にも JWT を検証する機能があります。入口で済むなら、そちらに任せたくなりますね。ただ、あちらが確かめるのは署名・`iss`・`exp` で、既定では `aud` を見ません。[Day 14](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) から、このシリーズでずっと見てきたのが `aud` です。

Envoy なら、`aud` まで確かめられます。なので、検証は ALB ではなく Envoy に置くほうが安心です。

<p align="center"><img src="images/ecs-hl-verify.drawio.svg" alt="図2のうち、Envoy の検証（jwt_authn）と、Cognito への JWKS 取得（点線）を濃くした図。ほかは薄い。" width="510"></p>
<p align="center"><b><i>図7：検証。Envoy の jwt_authn が、Cognito の公開鍵でトークンを確かめる</i></b></p>

## 認可：Verified Permissions ＋ アダプタ

仕様：[Verified Permissions の認可](https://docs.aws.amazon.com/verifiedpermissions/latest/userguide/authorization.html) ／ [AuthZEN を受けるサンプル](https://github.com/aws-samples/sample-authzen-interface-verified-permissions)

止める係は、Envoy の `ext_authz` です。聞く先の PDP は、Amazon Verified Permissions が合いそうです。ポリシーの置き場も、判定も、丸ごと任せられます。

ただ、この2つは直接は繋がりません。`ext_authz` は HTTP のリクエストをそのまま投げてくるだけで、Verified Permissions が受けるのは自分の API（`IsAuthorized`）だけです。間に、訳すアダプタが1枚要ります。

アダプタの仕事は3つです。

- `ext_authz` から届いた body を読んで、tool の名前（`params.name`）を取り出す。
- ユーザー（トークンの `sub`）を principal、tool を action として、`IsAuthorized` を呼ぶ。
- 答えが許可なら 200、拒否なら 403 を Envoy に返す。

置き場所は、Envoy の隣の ECS のサービスでよさそうです。`ext_authz` からは、サービス名で呼べます。

アダプタが Verified Permissions を呼ぶには、AWS の資格が要ります。ECS のタスクロールに、`IsAuthorized` を呼ぶ許可を付けます。

> [!TIP]
> ちなみに AWS は、Verified Permissions の手前に AuthZEN の口を立てるサンプルも公開しています。API Gateway（REST API）と Lambda で AuthZEN のリクエストを受け、`IsAuthorized` に訳す構成です。[Day 15](https://qiita.com/kou1046/items/057f506ac2f959e09589) のようにアプリの中に AuthZEN の PEP を持つなら、こちらが使えます。今回は Envoy から聞くので、アダプタ1枚で直接訳すほうが手軽です。

<p align="center"><img src="images/ecs-hl-judge.drawio.svg" alt="図2のうち、Envoy（PEP）→ アダプタ → Verified Permissions（PDP）の認可の経路を濃くした図。ほかは薄い。" width="510"></p>
<p align="center"><b><i>図8：認可。Envoy の ext_authz が、アダプタ経由で Verified Permissions に聞く</i></b></p>

## 集約と交換：集約サーバー ＋ Cognito

仕様：[Cognito の token exchange](https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-user-pools-token-exchange.html) ／ [resource server](https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-user-pools-define-resource-servers.html)

集約サーバーは、自作して ECS に載せることになります。MCP を話して `tools/list` を混ぜる仕事は、AWS の汎用の部品にはないからです（[Day 21](https://qiita.com/kou1046/items/f24233b4fd72b2fa1fe8)）。

交換は、issuer と同じ Cognito に頼めます。RFC 8693 の token exchange に対応しているからです。

gateway 宛て（`aud=gateway`）のトークンを、MCP サーバー宛て（`aud=mcp-a`）に付け替えるには、MCP サーバー A・B も resource server として登録しておきます。集約サーバーが、交換のリクエストの `audience` に相手の resource server を指定すると、交換後のトークンの `aud` がその値になります。

交換を頼む集約サーバーにも、資格が要ります。Cognito にアプリクライアントとして登録し、クライアント ID とシークレットで認証します。

注意点は2つです。

- ユーザープールが Essentials か Plus のプランであること。
- 交換できるのは、同じユーザープールのトークンだけ。

<p align="center"><img src="images/ecs-hl-agg.drawio.svg" alt="図2のうち、集約サーバー（集約・token exchange）と、Cognito への交換（点線）、MCP サーバー A・B への呼び出しを濃くした図。ほかは薄い。" width="510"></p>
<p align="center"><b><i>図9：集約と交換。集約サーバーが tool を1つにまとめ、Cognito で相手宛てのトークンに交換してから MCP サーバーへ渡す</i></b></p>

## 全体を振り返る

部品が出そろったので、通信を一覧にしておきます。どの通信も、誰がどの資格で呼ぶかを決めてあります。

ECS の中の通信は、ネットワークの節で見たとおり、セキュリティグループで絞ります。名前で呼べることと、呼んでいいことは別だからです。

Cognito や Verified Permissions に向かう通信は、NAT ゲートウェイを通って外へ出ます。こちらは、それぞれに資格が要ります。

| 通信 | 何を運ぶか | 何で認証するか |
| --- | --- | --- |
| クライアント → Cognito | ログインとトークンの取得 | 登録済みのクライアント ID |
| クライアント → ALB | MCP のリクエスト | なし（受けて流すだけ） |
| ALB → Envoy | 同じリクエスト | セキュリティグループ（ALB からだけ）と、ユーザーのトークン（gateway 宛て） |
| Envoy → Cognito | JWKS の取得 | 不要（公開鍵） |
| Envoy → アダプタ | `ext_authz` の問い合わせ | セキュリティグループ（Envoy からだけ） |
| アダプタ → Verified Permissions | `IsAuthorized` | タスクロール（IAM） |
| Envoy → 集約サーバー | 認可も通ったリクエスト | セキュリティグループ（Envoy からだけ） |
| 集約サーバー → Cognito | token exchange | クライアント ID とシークレット |
| 集約サーバー → MCP サーバー A・B | tool の呼び出し | セキュリティグループ（集約サーバーからだけ）と、交換後のトークン（相手宛て） |
| MCP サーバー A・B → Cognito | JWKS の取得 | 不要（公開鍵） |

## 感想

いままで手元で組んでいたものを AWS で組んでみると、考えることが意外と多かったです。

コストを抑えたくて、Lambda や API Gateway を挟めないかな、とも考えました。ただ、gateway を迂回して直接呼ばれないようにすることや、部品同士の名前解決まで考えると、全部を ECS に寄せるほうが素直でした。

正直、めっちゃだるいです。全部がパッケージになっている AgentCore や、MCP gateway のサービスに需要があるのも、わかる気がします。

## 次回

今回は、自前で組む構成を考えただけでした。次は、もう片方の AgentCore Gateway に、実際に MCP サーバーを繋いでみます。

## 参考文献

- [RFC 8693: OAuth 2.0 Token Exchange](https://www.rfc-editor.org/rfc/rfc8693.html)
- [RFC 8707: Resource Indicators for OAuth 2.0](https://www.rfc-editor.org/rfc/rfc8707.html)
- Amazon ECS：[開発者ガイド](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/Welcome.html) ／ [Service Connect](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/service-connect.html)
- ALB：[Application Load Balancer](https://docs.aws.amazon.com/elasticloadbalancing/latest/application/introduction.html) ／ [JWT の検証](https://docs.aws.amazon.com/elasticloadbalancing/latest/application/listener-verify-jwt.html)
- Envoy：[jwt_authn](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/jwt_authn_filter)
- Amazon Cognito：[token exchange](https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-user-pools-token-exchange.html) ／ [GetDerivedToken](https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/API_GetDerivedToken.html) ／ [resource server](https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-user-pools-define-resource-servers.html) ／ [アプリクライアント](https://docs.aws.amazon.com/cognito/latest/developerguide/user-pool-settings-client-apps.html) ／ [dynamic client registration](https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-user-pools-dynamic-client-registration.html)
- Amazon Verified Permissions：[認可の実装](https://docs.aws.amazon.com/verifiedpermissions/latest/userguide/authorization.html) ／ [AuthZEN を受けるサンプル](https://github.com/aws-samples/sample-authzen-interface-verified-permissions)（[ブログ](https://aws.amazon.com/blogs/security/how-to-support-openid-authzen-requests-with-amazon-verified-permissions)）
- 本シリーズ：[Day 15 AuthZEN と自作 PDP](https://qiita.com/kou1046/items/057f506ac2f959e09589) ／ [Day 18 検証・PEP を Envoy に](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d) ／ [Day 19 token exchange を Envoy に](https://qiita.com/kou1046/items/7465bd5563eb97a136fb) ／ [Day 20 MCP gateway を自作する](https://qiita.com/kou1046/items/58d18afafb26df01ac4c) ／ [Day 21 AgentCore Gateway の用語、多すぎ…？](https://qiita.com/kou1046/items/f24233b4fd72b2fa1fe8)
