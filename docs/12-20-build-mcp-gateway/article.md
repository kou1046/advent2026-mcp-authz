---
title: これまで作ってきた検証・認可・交換を寄せ集めて、MCP gateway を自作する
tags: MCP Envoy 認可 OAuth gateway
---

## 今日の問い

これまで、MCP サーバーの認可を少しずつ外に出してきました。トークンの検証、ツール単位の判定（PEP）、下流用のトークン交換。

[Day 18](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d) と [Day 19](https://qiita.com/kou1046/items/7465bd5563eb97a136fb) で、どれも Envoy に剥がせました。ただ、剥がしたピースはバラバラで、しかも交換を載せた gateway は MCP サーバーの後ろに立っていました。

前回の感想でも書きましたが、世間で「MCP gateway」と呼ばれるものは、立つ場所が違います。クライアントと MCP サーバーのあいだ、つまり手前に立って、複数の MCP サーバーを1つの入口に束ね、検証も認可も交換もそこで済ませます。

だったら、作ってみましょう。手前に立てて、これまで作ってきた検証・認可・交換を1台に寄せて、MCP サーバーを2台束ねる。

**これまで作ってきた検証・認可・交換を寄せ集めれば、MCP gateway は作れるのでしょうか。**

## TL;DR

- 手前に MCP gateway（Envoy ＋ 集約サーバー）を立て、検証・認可・交換を寄せて、2台の MCP サーバーを1つに束ねた。
- 複数の MCP サーバーの `tools/list` を1つに見せる集約は、Envoy の設定だけでは無理で、MCP を話す集約サーバーが要る。
- 検証と PEP は Envoy に残せた。交換は入口では済まず、集約サーバーに入れた。`tools/list` は1リクエストで2台を呼ぶので、相手ごとのトークンが要る。

## MCP gateway とは

参考：[agentgateway](https://agentgateway.dev/) ／ [AWS AgentCore Gateway](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway-using-mcp.html) ／ [Docker MCP Gateway](https://docs.docker.com/ai/mcp-catalog-and-toolkit/mcp-gateway/) ／ [IBM ContextForge](https://github.com/IBM/mcp-context-forge) ／ [Kong AI Gateway（MCP）](https://developer.konghq.com/ai-gateway/mcp/)

「MCP gateway」という言葉は、実は MCP の仕様には出てきません。実装や製品がそう呼んでいるだけで、指すものも少しずつ違います。ざっくり言えば、**クライアントと MCP サーバーのあいだに立つ proxy** のことです。

<p align="center"><img src="images/mcp-gateway-whatis.drawio.svg" alt="MCP gateway のざっくり位置図（上から下への流れ）。クライアントが1つの入口として上から MCP gateway に繋ぎ、gateway は下に並ぶ複数の MCP サーバー（A・B）へ振り分ける。gateway の中には token 検証・認可（ツール単位）・token exchange が入り、右の認可サーバーに検証や交換を頼む。複数の MCP を1つの入口に束ねる。" width="433"></p>
<p align="center"><b><i>図1：MCP gateway はクライアントと MCP サーバーのあいだに立ち、検証・認可・交換を引き受けて複数の MCP を1入口に束ねる</i></b></p>

ただの proxy と違うのは、素通しさせないところです。複数の MCP サーバーを1つの入口にまとめ、あたかも 1つの MCP サーバーのように見せかけます。

トークンの検証・ツール単位の認可・MCP サーバーへ渡すトークンの交換も引き受けます。

この形は、[Day 18](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d) で見た「PEP ごと手前に出す」（Gateway and Proxy Enforcement）と同じ系統です。Day 18 でやったのは proxy のほうで、アプリ1つの横に Envoy を1つ置きました。MCP gateway は gateway のほうで、複数のアプリの手前に1つだけ置いて、PEP を共有します。

既製品がいくつかあるようです。どれも多種多様な特徴があるようです。

- IBM ContextForge：複数の MCP を1つのエンドポイントに集約＋レジストリ
- AWS AgentCore Gateway：マネージドで集約、既存の API や Lambda も tool にして束ねる
- Docker MCP Gateway：interceptor で署名検証や secret のブロック（セキュリティ基盤寄り）
- agentgateway：MCP と A2A を1つで捌く、Kubernetes ネイティブ
- Kong：既存の API gateway に MCP を足す（OAuth 2.1・レジストリ）

この回で作るのは、検証・認可・交換と、複数の MCP サーバーを1つに見せるところまで。設定の配布や監査といった管理まわりは作りません。

## 前回までの部品を、手前の1台に積む

参考：[Day 18（検証・PEP を Envoy に）](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d) ／ [Day 19（token exchange を Envoy に）](https://qiita.com/kou1046/items/7465bd5563eb97a136fb)

[Day 18](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d) では、MCP サーバーのコードから、トークンの検証とツール単位の判定を Envoy に剥がしました。[Day 19](https://qiita.com/kou1046/items/7465bd5563eb97a136fb) では、同じく token exchange を剥がしました。手元にある部品は、この3つです。

Envoy のフィルターは、リクエストを上から順に通します。なので机上では、作った順に並べるだけです。

1. 検証：`jwt_authn` でトークンを検証する。Day 18 で作ったもの。
2. 判定：`ext_authz` で PDP に、この tool を呼んでいいかを聞く。これも Day 18。
3. 交換：`ext_authz` で交換アダプタに頼み、渡す相手宛てのトークンに付け替える。Day 19 で作ったもの。

<p align="center"><img src="images/stack-filters.drawio.svg" alt="MCP gateway（Envoy）の中身。クライアントが aud=gateway のトークンで繋ぎ、Envoy の中で検証（jwt_authn）→PEP（ext_authz→PDP）→token exchange（ext_authz）の3つを上から順に通る。検証は認可サーバーの JWKS を、PEP は PDP を、token exchange は交換アダプタ経由で認可サーバーを、それぞれ横で呼ぶ。前の2つを通ったものだけ、交換で aud=mcp-a に付け替えられて MCP サーバー A に渡る。" width="594"></p>
<p align="center"><b><i>図2：前回までの3つの部品を、手前の Envoy に積んだ形（机上の出発点）</i></b></p>

前の2つを通ったリクエストだけが、交換されて MCP サーバーに届きます。認可と交換はどちらも `ext_authz` で、1つ目は PDP に「通していいか」を、2つ目は交換アダプタに「トークン付け替えて」と頼む想定です。

交換では、クライアントの `aud=gateway` のトークンを、MCP サーバー A 宛て・B 宛てに付け替えてから渡します。agentgateway も、MCP サーバーへ渡す前に、そのサーバー宛てのトークンに[交換します](https://agentgateway.dev/docs/kubernetes/latest/documentation/security/backend-authn/token-exchange/mcp/)。

クライアントが繋ぐ先は gateway なので、トークンの `aud` も gateway になります。MCP サーバーは、自分宛てに付け替えられたトークンを検証するだけです。

## 1つの入口で2台を束ねる

ここまでは、MCP サーバーが1台の話でした。でも MCP gateway は、複数の MCP サーバーを束ねてこそです。2台に増やしてみます。

束ね方は2つあります。

- パスで分ける：`/a` と `/b` に振り分ける。Envoy のルーティングで済むが、クライアントからは MCP サーバーが2つ見えたまま。
- 集約する：2台の `tools/list` を合わせて、1つの MCP サーバーに見せる。

製品の MCP gateway が「束ねる」と言うとき、よく指すのは後者です。今回もこちらをやります。

ただ、返ってきたものを混ぜて返すのは、proxy ではなく MCP を話すアプリの仕事です。Envoy の設定だけではできません。

そこで**集約サーバー**を1つ立てます。クライアントから見れば MCP サーバー、A・B から見ればクライアント。Envoy が流す先は、この集約サーバーになります。

<p align="center"><img src="images/tools-list-merge.drawio.svg" alt="集約の流れ（上から下）。クライアントが tools/list を投げると（①）、点線枠「MCP gateway」の中の Envoy を通って集約サーバーへ。集約サーバーが A と B の両方に tools/list を投げ（②）、返ってきた tool を1つにまとめてクライアントに返す。クライアントには A と B の tool が1つの list で返る。" width="400"></p>
<p align="center"><b><i>図3：集約。クライアントの tools/list を Envoy が受け、集約サーバーが A・B に投げて、返ってきた tool を1つの list にまとめて返す</i></b></p>

こうなると、交換は入口では済みません。入口の Envoy を通った後に、リクエストが分かれてしまいます。

`tools/list` 1つで、A 宛てと B 宛ての2つのトークンが要ります。でも `ext_authz` にできるのは、1リクエストに1つの付け替えだけです。

置き場所は2つ考えられます。

- Envoy に出口用のリスナーを足し、集約サーバーから A・B への通信をそこに通す。[Day 19](https://qiita.com/kou1046/items/7465bd5563eb97a136fb) と同じく、`ext_authz` と交換アダプタで付け替える。集約サーバーは、トークンを付けたまま出すだけで済む。
- 集約サーバーの中で交換する。

今回は交換アダプタを足さず、集約サーバーの中に入れました。

検証と PEP は、手前の Envoy に残せます。検証はどのリクエストにも一律だし、tool 単位の判定も、プレフィックスを付けた `a__read_note` のような名前を body から見ればできます。

<p align="center"><img src="images/final-topology.drawio.svg" alt="最終構成（上から下への流れ）。Envoy と集約サーバーが1つの「MCP Gateway」枠にまとまっている。クライアントが aud=gateway のトークンで Envoy に繋ぐ。Envoy は検証（jwt_authn）と PEP（ext_authz→PDP）をやり、枠の外の認可サーバー（JWKS）と PDP を呼ぶ。その下の集約サーバー（MCP を話す）が tools/list マージ・tools/call 振り分け・token exchange をやる。token exchange は赤枠で、Envoy から引っ越してきたことを示す。gateway から MCP サーバー A・B へ、赤で aud=mcp-a / aud=mcp-b に付け替えて渡す。" width="535"></p>
<p align="center"><b><i>図4：最終構成。検証・PEP は Envoy に残り、交換（token exchange）は集約サーバーに入った</i></b></p>

認可を入口の1回で済ませることと、2台を1つに束ねること。この2つは、きれいには両立しませんでした。

## 作るもの

構成は図4のとおりです。[Day 18](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d) の軽量な認可サーバー（issuer）を流用し、**集約サーバー**と2台の MCP サーバーを足します。下流 API はありません。手前に立つ gateway では、MCP サーバーそのものが「渡す相手」になるためです。

- 認可サーバー：`aud=gateway` のユーザーのトークンを発行する。相手宛ての `aud` に付け替えて再発行する、交換の口も持つ。
- Envoy：検証（`jwt_authn`）と PEP（`ext_authz` → PDP）。通ったら集約サーバーへ流す。
- PDP：tool 単位の判定。
- 集約サーバー：2台の `tools/list` をマージし、`tools/call` を振り分け、相手ごとに交換する。今回足すもの。
- MCP サーバー A・B：自分宛て（`aud=mcp-a` / `aud=mcp-b`）のトークンだけ受け付ける。

ラボは簡略化しています。MCP は JSON-RPC を HTTP の POST でやり取りする同期の形で、SSE やセッションはありません。

交換の口も RFC 8693 そのものではなく、issuer に足した自作の簡略版です。[Day 19](https://qiita.com/kou1046/items/7465bd5563eb97a136fb) で要った client secret によるクライアント認証は省いていて、キャッシュも元のトークンの期限までは見ていません。本番では、[Day 19](https://qiita.com/kou1046/items/7465bd5563eb97a136fb) のように認可サーバーの token exchange を使います。

### 集約サーバーが MCP を束ねる

- `tools/list`：A と B に投げて、返ってきた tool を1つにまとめる。名前がぶつからないよう `a__` / `b__` を付ける。
- `tools/call`：名前のプレフィックスで振り分け先を決め、プレフィックスを剥がして backend に渡す。
- 交換：振り分け先が決まってから、`aud=gateway` のトークンを、`aud=mcp-a` のような backend 宛てに付け替える。結果は、ユーザーと backend の組ごとにキャッシュ。

```go
// tools/list：A・B の tools を集め、各 tool 名に a__ / b__ を付けて1つにまとめる。
for _, b := range a.backends {
    token, _, _ := a.tokenFor(userToken, b, false) // discovery のトークンは使い捨て
    res, _ := a.forward(b, req.raw, token)
    tools, _ := res["tools"].([]any)
    for _, t := range tools {
        tm := t.(map[string]any)
        tm["name"] = b.prefix + tm["name"].(string) // a__read_note / b__read_note
        merged = append(merged, tm)
    }
}

// tools/call：接頭辞で backend を決めて剥がし、トークンを backend 宛てに交換して転送する。
b := a.backendForTool(name)                 // a__read_note -> backend a
bare := strings.TrimPrefix(name, b.prefix)  // -> read_note（これを backend に渡す）
// ...（転送用 body の params.name を bare に差し替え）...
token, cached, _ := a.tokenFor(userToken, b, true) // (sub, backend) でキャッシュ
a.logger.Info("tools/call exchange", "tool", name, "backend", b.name,
    "from_aud", claim(userToken, "aud"), "to_aud", claim(token, "aud"), "cached", cached)
res, _ := a.forward(b, fwd, token)          // 新トークンを Authorization に載せて backend の /mcp へ
```

### Envoy は検証と PEP だけ

Envoy の仕事は、[Day 18](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d) と同じ2つです。`jwt_authn` でトークンを検証し、`ext_authz` で PDP に聞く。通ったものだけ、集約サーバーへ流します。

```yaml
route_config:
  virtual_hosts:
  - name: aggregator
    domains: ["*"]
    routes:
    - match: { prefix: "/" }
      route: { cluster: aggregator }   # 通ったものだけ集約サーバーへ
http_filters:
# ① 検証：aud=gateway のユーザートークンだけ通す。sub を x-mcp-user に起こす。
- name: envoy.filters.http.jwt_authn
  typed_config:
    "@type": .../jwt_authn.v3.JwtAuthentication
    providers:
      local:
        issuer: "http://issuer:9000"
        audiences: ["gateway"]
        forward: true   # 集約サーバーが交換の subject_token に使うので、元トークンを残す
        remote_jwks:
          http_uri: { uri: "http://issuer:9000/.well-known/jwks.json", cluster: issuer, timeout: 5s }
          cache_duration: { seconds: 300 }
        claim_to_headers:
        - { header_name: "x-mcp-user", claim_name: "sub" }
    rules:
    - match: { prefix: "/" }
      requires: { provider_name: "local" }
# ② PEP：body（JSON-RPC）ごと PDP に聞く＝tool 名まで見える。
- name: envoy.filters.http.ext_authz
  typed_config:
    "@type": .../ext_authz.v3.ExtAuthz
    http_service:
      server_uri: { uri: "http://pdp:9200", cluster: pdp, timeout: 2s }
      path_prefix: "/ext_authz"
    with_request_body: { max_request_bytes: 65536, allow_partial_message: false }
    failure_mode_allow: false   # PDP 落ちは fail-closed
- name: envoy.filters.http.router
```

### MCP サーバーは自分の aud だけ

MCP サーバー A・B は、届いたトークンが自分宛て（`aud=mcp-a` / `aud=mcp-b`）かを検証するだけです。

```go
// 届いたトークンを確かめる。aud が自分（MCP_AUD = mcp-a / mcp-b）でなければ 401。
token := bearer(r.Header.Get("Authorization"))
claims, err := s.verifier.Verify(token, s.aud) // 署名・iss・exp ＋ aud==s.aud
if err != nil {
    w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
    http.Error(w, "invalid_token: "+err.Error(), http.StatusUnauthorized)
    return
}
// read_note は、受け取ったトークンの aud と sub を結果に入れて返す（付け替えを目で確認するため）。
payload := map[string]any{"server": s.name, "aud": s.aud, "sub": sub}
```

MCP サーバーが検証コードを自分で持つのは、[Day 18](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d) の「検証はアプリから剥がす」話と裏腹ですが、コンテナを増やさないための割り切りです。

筋を通すなら、各 MCP サーバーの手前にも Envoy（`jwt_authn` の `audiences: [mcp-a]`）を立てて、この `aud` チェックごと剥がせます。

### 実際に作ったもの

- https://github.com/kou1046/advent2026-mcp-authz/tree/main/days/12-20-build-mcp-gateway

## 試してみる

`make up` で6つのサービスを立ち上げ、`make exp` で alice と bob として gateway を叩きます。見たいのは2つ。MCP サーバーが2台あるのにクライアントからは1つに見えること、そして A には A 宛て・B には B 宛てのトークンが届くことです。

```
① alice：ログインする（issuer /token）
  もらったトークン  aud=[gateway]  azp=seed  sub=alice

② initialize（Envoy 経由で集約サーバーへ）
  initialize         → 200 ✓ 通過  serverInfo={name:mcp-gateway version:0.1.0} capabilities=[tools]

③ tools/list（A・B がマージされて1つに見える）
  tools/list         → 200 ✓ 通過  tools=[a__read_note b__read_note]

④ tools/call a__read_note（A へ振り分け。aud が mcp-a に付け替わる）
  a__read_note       → 200 ✓ 通過  result={"aud":"mcp-a","server":"A","sub":"alice"}

⑤ tools/call b__read_note（B へ振り分け。aud が mcp-b に付け替わる）
  b__read_note       → 200 ✓ 通過  result={"aud":"mcp-b","server":"B","sub":"alice"}

⑥ もう一度 a__ / b__（集約サーバーのトークンキャッシュが効く）
  a__read_note (2)   → 200 ✓ 通過  result={"aud":"mcp-a","server":"A","sub":"alice"}
  b__read_note (2)   → 200 ✓ 通過  result={"aud":"mcp-b","server":"B","sub":"alice"}

⑦ トークン無しで叩く
  no token           → 401 ✗ Envoy 検証で拒否  Jwt is missing

⑧ bob で b__read_note
  bob b__read_note   → 403 ✗ Envoy PEP で拒否  {"error":"forbidden","reason":"policy: bob cannot call b__read_note"}
  bob a__read_note   → 200 ✓ 通過  result={"aud":"mcp-a","server":"A","sub":"bob"}
```

番号ごとに、構成図のどこが動いたのかを見ていきます。濃いところが、その番号で動いた部分です。

①は、ログインするだけ。gateway に渡すためのトークンなので、`aud` は gateway です。

<p align="center"><img src="images/exp-1-login.drawio.svg" alt="①の図。構成図のうち、クライアントと認可サーバーだけが濃く、クライアントから認可サーバーへ『① ログイン（aud=gateway をもらう）』の矢印。gateway の中（Envoy・集約サーバー）と MCP サーバーは薄い。" width="450"></p>
<p align="center"><b><i>図5：① ログイン。クライアントが認可サーバーからトークンをもらう（gateway はまだ出てこない）</i></b></p>

②は initialize。Envoy の検証と PEP を通って集約サーバーへ、集約サーバーから A・B へ。まず端から端まで、一度通します。

<p align="center"><img src="images/exp-2-initialize.drawio.svg" alt="②の図。クライアントから Envoy、Envoy から集約サーバー、集約サーバーから A と B までの経路が赤く濃い。端から端まで通っている。" width="450"></p>
<p align="center"><b><i>図6：② initialize が、クライアントから A・B まで端まで通る</i></b></p>

③は tools/list。集約サーバーが A・B に投げて、返ってきた tool を1つにまとめて返します。`tools=[a__read_note b__read_note]` のとおり、2台ぶんが1つの list に並びました。

<p align="center"><img src="images/exp-3-list.drawio.svg" alt="③の図。集約サーバーの『tools/list マージ』が赤く強調され、集約サーバーから A・B への矢印も赤い。2台の tool をまとめる所が主役。" width="450"></p>
<p align="center"><b><i>図7：③ tools/list。集約サーバーが A・B の tool を1つにまとめる</i></b></p>

④⑤が肝です。`a__read_note` を呼ぶと A に、`b__read_note` を呼ぶと B に流れ、届いたトークンを覗くと A には `aud=mcp-a`、B には `aud=mcp-b`。クライアントが出したのは `aud=gateway` の1枚だけなのに、相手ごとに宛先が付け替わっています。

<p align="center"><img src="images/exp-4-call-a.drawio.svg" alt="④の図。集約サーバーの『tools/call 振り分け』と『token exchange』が赤く、集約サーバーから MCP サーバー A への『aud=mcp-a』の矢印も赤い。B 側（aud=mcp-b と MCP サーバー B）は薄い。" width="450"></p>
<p align="center"><b><i>図8：④ a__read_note を A へ。トークンを aud=mcp-a に付け替える</i></b></p>

<p align="center"><img src="images/exp-5-call-b.drawio.svg" alt="⑤の図。④と左右対称。集約サーバーから MCP サーバー B への『aud=mcp-b』の矢印が赤く、A 側は薄い。" width="450"></p>
<p align="center"><b><i>図9：⑤ b__read_note を B へ。トークンを aud=mcp-b に付け替える</i></b></p>

集約サーバーのログにも、そのまま出ます。

```
msg="tools/list merged"    count=2  names=["a__read_note","b__read_note"]
msg="tools/call exchange"  tool="a__read_note"  backend="a"  from_aud=["gateway"]  to_aud=["mcp-a"]  sub="alice"  cached=false
msg="tools/call exchange"  tool="b__read_note"  backend="b"  from_aud=["gateway"]  to_aud=["mcp-b"]  sub="alice"  cached=false
msg="tools/call exchange"  tool="a__read_note"  backend="a"  from_aud=["gateway"]  to_aud=["mcp-a"]  sub="alice"  cached=true
msg="tools/call exchange"  tool="b__read_note"  backend="b"  from_aud=["gateway"]  to_aud=["mcp-b"]  sub="alice"  cached=true
```

⑥でもう一度同じ2つを呼ぶと、ログは `cached=true`。相手ごとに1回交換したら、認可サーバーには行かず、キャッシュから返します。

<p align="center"><img src="images/exp-6-cache.drawio.svg" alt="⑥の図。④⑤と同じ A・B への流れだが、『token exchange』から認可サーバーへの『交換を頼む』の矢印と認可サーバーだけが薄い。キャッシュで済んで認可サーバーに行かないことを示す。" width="450"></p>
<p align="center"><b><i>図10：⑥ 2回目はキャッシュから返し、認可サーバーには行かない</i></b></p>

⑦⑧は、検証と PEP が Envoy に残っていることの確認です。

⑦ トークン無しで叩くと、Envoy の `jwt_authn` が弾いて 401。集約サーバーまでは届きません。

<p align="center"><img src="images/exp-7-notoken.drawio.svg" alt="⑦の図。クライアントから Envoy への矢印と『検証（jwt_authn）』だけが赤く、集約サーバーから先はすべて薄い。検証で止まる。" width="450"></p>
<p align="center"><b><i>図11：⑦ トークン無し。Envoy の検証で 401、集約サーバーまで届かない</i></b></p>

⑧ bob で `b__read_note` を呼ぶと、Envoy の `ext_authz` が PDP に聞いて 403。これも集約サーバーまで届きません。bob でも `a__read_note` は通るので、「bob には `b__read_note` だけ deny」という PDP のルールが効いているのが分かります。

<p align="center"><img src="images/exp-8-deny.drawio.svg" alt="⑧の図。『PEP（ext_authz → PDP）』と PDP への『聞く』の矢印、PDP が赤く、集約サーバーから先はすべて薄い。PEP で止まる。" width="450"></p>
<p align="center"><b><i>図12：⑧ bob の b__read_note。Envoy の PEP が PDP に聞いて 403</i></b></p>

## 世の MCP gateway と並べる

作ったものと、作らなかったものを並べてみます。

| 役割 | 今回 | どこに |
| --- | --- | --- |
| トークンの検証 | 作った | Envoy の jwt_authn |
| ツール単位の認可 | 作った | Envoy の ext_authz → PDP |
| token exchange | 作った | 集約サーバー。交換の口は簡略版 |
| 集約 | 作った | 集約サーバー |
| 設定をライブで配るコントロールプレーン | 作っていない | |
| 監査・観測 | 作っていない | |

検証・認可・交換に加えて、集約まで、ひととおり作れました。作っていないのは、設定をライブで配るコントロールプレーンと、監査・観測です。[agentgateway](https://agentgateway.dev/) や [AWS AgentCore Gateway](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway-using-mcp.html) のような製品は、この管理まわりまで含めて提供しています。

## 感想

手前に立てて、検証・認可・交換を寄せて、2台を1つに束ねる。簡略版ではありますが、MCP Gateway をひととおり作れました。

ここで、ひとつ引っかかります。

これまで Envoy を置いてきたのは、MCP サーバーというアプリから、認可の仕事を剥がすためでした。でも集約サーバーは、MCP サーバーとは別に立てた専用のサーバーです。検証も判定も交換もここに寄せたところで、MCP サーバーの仕事が増えるわけではありません。

だったら Envoy をやめて、全部そこでやればよくない？

実際、そうしている製品もあります。1つにまとまっていれば、動かすものも設定も1か所で済みます。

それでも自分が今回 Envoy を残したのは、検証と一律の判定を、自分で書かずに設定で済ませたかったからです。設定で済むものは Envoy に任せて、残った集約と交換だけを自分で書きました。

あと、Envoy で解決するとなんかかっこいいから。自分だけ？

## 次回

今日の gateway は、手前に立って検証・認可・交換を引き受け、2台の MCP サーバーを1つに束ねました。でも、手元の docker の中の話です。

次回は、これを AWS に出してみます。

## 参考文献

- [RFC 8693: OAuth 2.0 Token Exchange](https://www.rfc-editor.org/rfc/rfc8693.html)
- MCP 仕様：[Authorization](https://modelcontextprotocol.io/specification/2025-06-18/basic/authorization)（受け取ったトークンの素通し禁止・下流は別トークン・aud の検証）
- Envoy：[jwt_authn](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/jwt_authn_filter) ／ [ext_authz](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/ext_authz_filter)
- MCP gateway 製品：[agentgateway](https://agentgateway.dev/) ／ [AWS AgentCore Gateway](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway-using-mcp.html) ／ [Docker MCP Gateway](https://docs.docker.com/ai/mcp-catalog-and-toolkit/mcp-gateway/) ／ [IBM ContextForge](https://github.com/IBM/mcp-context-forge) ／ [Kong AI Gateway](https://developer.konghq.com/ai-gateway/mcp/) ／ [Envoy AI Gateway（The Agent Router）](https://theagentrouter.ai/blog/mcp-implementation/)
- 本シリーズ：[Day 18 検証・PEP を Envoy に剥がす](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d) ／ [Day 19 token exchange を Envoy に剥がす](https://qiita.com/kou1046/items/7465bd5563eb97a136fb)
