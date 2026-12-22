---
title: AgentCore Gateway の用語、多すぎ…？ 自作した MCP gateway で紐解く
tags: MCP AWS AgentCore Cognito 認可
---

## 今日の問い

MCP gateway は、クライアントと MCP サーバーのあいだに立つ proxy です。複数の MCP サーバーを1つに見せて、トークンの検証・認可・交換を引き受けます。

[Day 20](https://qiita.com/kou1046/items/58d18afafb26df01ac4c) では、これを自作しました。ただし、手元の docker の中で動くところまでです。

これを AWS に出すなら、マネージドに任せる手があります。Amazon Bedrock AgentCore です。その中の Gateway が、MCP gateway に当たります。

さっそくドキュメントを開いてみると、Gateway、Identity、Policy、inbound auth、interceptor、target、OBO。

名前が多い。どれが何の部品なのか、全然わからん。

でも、やっていることは Day 20 と同じはずです。検証して、判定して、集約して、交換する。それなら、自作した部品を1つずつ当てはめていけば、読めるのではないでしょうか。

**自作した MCP gateway の部品は、AgentCore の中のどれに当たるのでしょうか。**

今回は手を動かさず、公式ドキュメントを読んで対応を整理する回です。先に、手組みで AWS に出すとどこまで任せられるかも見ておきます。

## TL;DR

- AgentCore Gateway まわりの用語は、MCP gateway の4つの仕事に当てはまる。inbound auth は検証、Policy と interceptor は判定、MCP target は集約、OBO は交換。
- 手組みなら、発行と交換は Cognito に、PDP は Verified Permissions に任せられる。自作で残るのは、body を読む PEP と集約。
- AgentCore なら、その PEP と集約も Gateway の中に入る。自分で書くのは、Cedar のポリシーと、外の PDP に聞きたいときの interceptor（Lambda）だけ。
- 部品は同じ。違うのは、誰が動かすかと、どこまで自分で変えられるか。

## おさらい：Day 20 で作った gateway

[Day 20](https://qiita.com/kou1046/items/58d18afafb26df01ac4c) の gateway は、5つの部品でできていました。それぞれの役割と、Day 20 での実装です。

- issuer：トークンを発行する認可サーバー。自作。
- 検証：届いたトークンが本物で、自分宛てかを確かめる。Envoy の `jwt_authn`。
- 判定：tool を呼んでいいかを決めて（PDP）、だめなら止める（PEP）。自作の PDP と、Envoy の `ext_authz`。
- 集約：複数の MCP サーバーの tool を、1つの一覧にまとめる。自作の集約サーバー。
- 交換：届いたトークンを、相手の MCP サーバー宛てに替える。集約サーバーが issuer に頼む。

<p align="center"><img src="images/day20-final-topology.drawio.svg" alt="（Day 20 再掲）自作した gateway の最終構成（上から下への流れ）。クライアント → Envoy → 集約サーバー → MCP サーバー A・B。Envoy が検証（jwt_authn）と PEP（ext_authz→PDP）、集約サーバーが tools/list のマージと token exchange を担う。検証・PEP は Envoy に残り、交換は集約サーバーに入っている。脇に認可サーバーと PDP。" width="500"></p>
<p align="center"><b><i>図1：（Day 20 の再掲）自作した gateway の最終構成。検証・PEP は Envoy、集約と交換は集約サーバー</i></b></p>

この5つを AWS に出します。まず手組み、次に AgentCore の順で見ていきます。

## 手組みで AWS に出す

Envoy と集約サーバーは、コンテナのまま ECS に載せます。入口には ALB を置きます。ここは素直です。

そのうえで、認可まわりを AWS のマネージドに任せられるかを、部品ごとに見ていきます。

### 任せられるもの

仕様：[Cognito の token exchange](https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-user-pools-token-exchange.html) ／ [Verified Permissions の認可](https://docs.aws.amazon.com/verifiedpermissions/latest/userguide/authorization.html)

- issuer：Amazon Cognito のユーザープール。OAuth の認可サーバーになり、JWKS もトークンエンドポイントも配る。
- 交換：同じく Cognito。`GetDerivedToken` という操作で、相手宛てに `aud` を絞ったトークンを発行する。RFC 8693 の token exchange です。
- PDP：Amazon Verified Permissions。Cedar でポリシーを書くマネージドな PDP。

交換を頼むのは、Day 20 と同じく集約サーバーです。頼む先が、自作の `/exchange` から Cognito に変わります。

PDP は、少しだけ書くものが残ります。Verified Permissions は自分の API（`IsAuthorized`）で答えるので、Envoy の `ext_authz` との間を訳すアダプタが1枚要ります。AWS は、これを AuthZEN の形で受ける[サンプル](https://aws.amazon.com/blogs/security/how-to-support-openid-authzen-requests-with-amazon-verified-permissions)も公開しています。[Day 15](https://qiita.com/kou1046/items/057f506ac2f959e09589) で作った AuthZEN の PEP が、ここで使えそうです。

### 残るもの

仕様：[Lambda オーソライザーの入力](https://docs.aws.amazon.com/apigateway/latest/developerguide/api-gateway-lambda-authorizer-input.html)

残るのは、判定の PEP と、集約です。

まず PEP。tool 単位で判定するには、tool の名前が要ります。MCP では、それは HTTP のパスではなく、body の `params.name` に入っています。

AWS で入口の認可と言えば、API Gateway のオーソライザーです。でも Lambda オーソライザーに渡るイベントの定義には、ヘッダーやクエリ文字列はあっても、body がありません。
認可制御の材料に tool 名が必要ですが、それは body に入っているので MCP の用途では使えなさそうです。

なので、body を読む PEP は、Envoy の `ext_authz` のまま残ります。Envoy が残るなら、検証も `jwt_authn` のままで足ります。

次に集約。複数台の下流 MCP サーバーの `tools/list` を取りに行き、名前がぶつからないように混ぜて、1つにして返す仕事です。これは [Day 20](https://qiita.com/kou1046/items/58d18afafb26df01ac4c) で見たとおり、MCP を話すアプリにしかできません。

<p align="center"><img src="images/aws-compare.drawio.svg" alt="手組みで AWS に出す構成（上から下への流れ、各 AWS サービス箱の左上にアイコン）。クライアント → ALB → 点線枠「MCP gateway（ECS）」の中の Envoy（検証・判定）と赤い集約サーバー（自作）→ MCP サーバー A・B。PDP は「ECS で自作」か「AWS Verified Permissions」、issuer（AS）は「ECS で自作」か「AWS Cognito」を選べる。" width="640"></p>
<p align="center"><b><i>図2：手組みで AWS に出す。入口は ALB、検証・判定・集約は ECS（Envoy と集約サーバー）。PDP と issuer は、ECS で自作するか AWS マネージド（Verified Permissions / Cognito）に任せるか選べる</i></b></p>

## AgentCore の中を、部品の名前で読む

その2つを、MCP が分かる状態で持っているマネージドが、[Amazon Bedrock AgentCore Gateway](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway.html) です。

ドキュメントの用語を、Day 20 の部品に当てはめていきます。

| 役割 | Day 20 で作ったもの | AgentCore での名前 |
| --- | --- | --- |
| トークンを確かめる | 検証（`jwt_authn`） | inbound auth |
| 呼んでいいか聞いて、止める | PEP（`ext_authz`） | interceptor |
| 呼んでいいか決める | PDP | Policy |
| 複数のサーバーを1つに見せる | 集約サーバー | Gateway の MCP target |
| 相手宛てのトークンに替える | 交換 | Identity の OBO |

<p align="center"><img src="images/agentcore.drawio.svg" alt="AgentCore に任せた構成（上から下への流れ）。クライアント → AgentCore Gateway（中に inbound auth（検証）・Policy／interceptor（判定）・MCP target（集約）の3カード）→ MCP サーバー A・B。脇に AgentCore Identity（OBO 交換）、その先に認可サーバー（ECS で自作 か AWS Cognito）。Gateway から Identity へ点線「交換」、Identity から認可サーバーへ点線「発行を頼む」。" width="440"></p>
<p align="center"><b><i>図3：AgentCore に任せると。検証・判定・集約が Gateway の中（inbound auth・Policy／interceptor・MCP target）に入り、交換は Identity の OBO。認可サーバーは手組みと同じ2択</i></b></p>

### 検証は inbound auth

仕様：[Set up inbound authorization for your gateway](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway-inbound-auth.html)

Gateway に、認可サーバーの discovery URL と、受け付ける `aud`・クライアント ID を設定します。Envoy の `jwt_authn` に `issuer` と `audiences` を書いたのと、同じ形です。

失敗したときは、401 と一緒に `WWW-Authenticate` で `resource_metadata` を返します。Day 20 のラボで省いた PRM も、ここには入っています。

### 判定は Policy と interceptor

仕様：[Policy in AgentCore](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/policy.html) ／ [Policy のコアコンセプト](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/policy-core-concepts.html) ／ [Gateway interceptors](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway-interceptors.html)

判定には、口が2つあります。

1つ目は Policy。Cedar でポリシーを書くと、Gateway が tool の呼び出しごとに評価します。PEP と PDP が、Gateway の中に一緒に入っている形です。

```cedar
permit(
  principal is AgentCore::OAuthUser,
  action == AgentCore::Action::"InsuranceAPI___file_claim",
  resource == AgentCore::Gateway::"arn:aws:bedrock-agentcore:us-west-2:111122223333:gateway/insurance-gw-a1b2c3d4e5"
)
when {
  principal.hasTag("scope") &&
  principal.getTag("scope") like "*insurance:claim*"
};
```

principal はトークンの `sub` から作られ、ほかのクレームはタグとして読めます。tool の引数も `context.input` で条件に使えます。

Policy は、`tools/list` の結果も絞ります。クライアントに返るのは、そのユーザーが呼べる tool だけです。

2つ目は interceptor。リクエストごとに Lambda を走らせる差し込み口です。Lambda には JSON-RPC の body が渡り、自前のレスポンスを返せば、その場で打ち切れます。用途として、外部の認可サービスを呼ぶことも挙げられています。

こちらは、Envoy の `ext_authz` と同じ役目に使えます。Cedar 以外の PDP を使いたければ、ここから呼ぶことになります。

### 集約は MCP target

仕様：[MCP servers targets](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway-target-MCPservers.html)

既存の MCP サーバーを target として登録すると、Gateway がその `tools/list` を取りに行き、1つのカタログにまとめてクライアントに見せます。Day 20 の集約サーバーが、まるごとここに入ります。

### 交換は OBO

仕様：[On-behalf-of token exchange with AgentCore Identity](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/on-behalf-of-token-exchange.html)

target ごとの認可方式に、`TOKEN_EXCHANGE` を選べます。Gateway が、受け取ったユーザーのトークンを、相手宛てのトークンに交換してから渡します。RFC 8693 です。

ただ、交換そのものをやるのは AWS ではありません。AgentCore Identity は、利用者の認可サーバーに交換を頼む仲介役です。認可サーバーが Cognito なら、交換するのは手組みのときと同じ Cognito。変わるのは、頼む側が集約サーバーから Gateway になることだけです。

受け取ったトークンをそのまま渡す方式もありますが、ドキュメントは本番では推奨しない、としています。[Day 14](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) から追ってきた「素通しはだめ、相手ごとに交換する」と、同じ結論です。

## 並べてみる

| 部品 | 手組み AWS | AgentCore |
| --- | --- | --- |
| 入口 | ALB ＋ Envoy（ECS） | Gateway |
| 検証 | Envoy の `jwt_authn` | [inbound auth](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway-inbound-auth.html) |
| PEP | Envoy の `ext_authz` | Gateway の中。外に聞くなら [interceptor](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway-interceptors.html) |
| PDP | 自作、または [Verified Permissions](https://docs.aws.amazon.com/verifiedpermissions/latest/userguide/authorization.html)（Cedar）＋アダプタ | [Policy](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/policy.html)（Cedar） |
| 集約 | 自作の集約サーバー（ECS） | [MCP target](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway-target-MCPservers.html) |
| 交換を頼む側 | 自作の集約サーバー | [Identity の OBO](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/on-behalf-of-token-exchange.html) |
| 交換する側 | 認可サーバー（自作、または [Cognito](https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-user-pools-token-exchange.html)） | 認可サーバー（Cognito など） |
| issuer | 自作、または Cognito | Cognito など |

表の注を3つ。

- Cognito の token exchange は、Essentials か Plus のプランで、アカウントで有効になっている必要がありそうです。交換では refresh token は出ません。
- ALB にも JWT を検証する機能がありますが、既定では `aud` を見ないっぽいです。Envoy があるなら、そちらで見れば足ります。

手組みの列では、検証・PEP・集約・交換を頼む側の4つが、Envoy と集約サーバーの2つに分かれて ECS に載ります。AgentCore の列では、その4つが Gateway 1つに入ります。便利だ。

## 感想

並べてみると、AgentCore が紐解けた気がします。

inbound auth は、あの `jwt_authn`。interceptor は、あの `ext_authz`。OBO は、あの `aud` の付け替え。ドキュメントを開いたときは知らない名前の列だったのに、読み終わると全部、作ったことのあるものでした。

手組みなら、Envoy の設定も集約サーバーのコードも手元にあり、PDP も好きに差し替えられます。AgentCore でも interceptor から外の PDP は呼べますが、口は Lambda に限られます。そのかわり、手組みはコンテナも設定の配布も監視も、自分で持ちます。AgentCore なら、そこは Managed です。自分で書くのは、ポリシーと、要るなら interceptor の Lambda だけです。

## 次回

今回は、部品の名前を並べただけです。次回は、手組みのほうをもう一歩具体的にします。これまで手元の docker で作ってきた構成を、AWS に出すとどうなるのか。ALB、ECS、Cognito、Verified Permissions をどう繋ぐのか、構成図に落としてみます。

## 参考文献

- [RFC 8693: OAuth 2.0 Token Exchange](https://www.rfc-editor.org/rfc/rfc8693.html)
- Amazon Bedrock AgentCore：[Gateway](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway.html) ／ [MCP servers targets](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway-target-MCPservers.html) ／ [inbound auth](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway-inbound-auth.html) ／ [interceptors](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway-interceptors.html) ／ [Policy](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/policy.html) ／ [Policy のコアコンセプト](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/policy-core-concepts.html) ／ [On-Behalf-Of 交換](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/on-behalf-of-token-exchange.html)
- Amazon Cognito：[token exchange](https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-user-pools-token-exchange.html)
- Amazon Verified Permissions：[認可の実装](https://docs.aws.amazon.com/verifiedpermissions/latest/userguide/authorization.html) ／ [AuthZEN のリクエストを受けるサンプル](https://aws.amazon.com/blogs/security/how-to-support-openid-authzen-requests-with-amazon-verified-permissions)
- API Gateway：[Lambda オーソライザーの入力](https://docs.aws.amazon.com/apigateway/latest/developerguide/api-gateway-lambda-authorizer-input.html)
- ALB：[JWT の検証](https://docs.aws.amazon.com/elasticloadbalancing/latest/application/listener-verify-jwt.html)
- 本シリーズ：[Day 20 MCP gateway を自作する](https://qiita.com/kou1046/items/58d18afafb26df01ac4c)
