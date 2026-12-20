---
title: token exchange をアプリケーションから剥がして、Envoy の gateway に寄せる
tags: MCP Envoy 認可 OAuth tokenexchange
---

## 今日の問い

MCP サーバーは、自分で完結せず下流の API を呼ぶことがあります。そのとき受け取ったトークンをそのまま渡すのは危ないので、下流専用にスコープを絞ったトークンに**交換**してから渡す。これが token exchange でした（[Day 14](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3)）。

[前回](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d)、トークンの検証と PEP は Envoy に剥がせました。検証は、入ってくるリクエスト全部に同じことをするだけ。

でも token exchange は少し事情が違います。**出ていく**リクエストに対して、ユーザーごと・渡す相手ごとに、認可サーバー（の token endpoint）へ交換を頼みに行く仕事です。

**token exchange も、Envoy に剥がせるのでしょうか。**

## TL;DR

- token exchange も Envoy に剥がせる。ただし Envoy 本体に token exchange のフィルターは無いので、ext_authz から呼ぶアダプタに、交換をやらせる形。
- MCP に残ったのは、受け取ったトークンを付けたまま出す1行だけ。交換のコードも、client secret も、認可サーバーの場所も、MCP は知らなくてよくなった。
- 置き方は sidecar 方式と gateway 方式の2つ。今回は、1台で束ねる gateway 方式で作った。
- ただし今回の gateway は、MCP サーバーの後ろに立つ、下流 API 向けのもの。巷で話題の MCP gateway は MCP サーバーの手前に立つので、別物になる。

## token exchange をアプリケーションから剥がすには

仕様：[RFC 8693: OAuth 2.0 Token Exchange](https://www.rfc-editor.org/rfc/rfc8693.html)

[前回](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d) Envoy でリクエストの検証と PEP をアプリケーションから剥がしました。

今回の token exchange は出ていく通信をキャッチして forward proxy っぽい挙動をさせる必要があります。また、トークンの宛先も、渡す相手ごとに変わります。

<p align="center"><img src="images/verify-vs-exchange.drawio.svg" alt="検証（入口）と token exchange（出口）の対比。どちらもリクエストから始まり、Service の箱の中にアプリと Envoy が同居する。左の検証：リクエスト（aud=mcp）→ Service 内の Envoy（検証）→ アプリ。Envoy は認可サーバーから JWKS を一度取るだけで、トークンは aud=mcp のまま変わらない。誰でも同じルールでステートレス。右の token exchange：リクエスト（aud=mcp）→ Service 内のアプリ → Envoy（交換）→ 下流 A。Envoy が相手ごとに認可サーバー（token endpoint）を呼んで、aud を downstream-a に付け替えてから下流へ送る。ユーザー×相手ごとで、状態（キャッシュ）を持つ。" width="666"></p>
<p align="center"><b><i>図1：検証は見るだけ／token exchange は相手ごとに aud を付け替える</i></b></p>

検証は、1つのルールを置けば全部に同じように効く仕事でした。届いたトークンを見るだけで、中身には触りません。

token exchange は、出口で・ユーザーと相手の組ごとに、認可サーバーへ頼んでトークンを作り替えます。頼むための client secret も要ります。この仕事を Envoy のどこに担わせるか、が次の話です。

## Envoy で token exchange をどう剥がすか

検証は `jwt_authn` 一発でした。token exchange はそう簡単にいきません。

まず、**Envoy には調べた感じ RFC 8693 のトークン交換フィルターがありませんでした。**

いちばん近い [`credential_injector`](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/credential_injector_filter) も、client_credentials、つまりワークロード自身の資格情報を注入するフィルターで、ユーザーの代理（on-behalf-of、以下 OBO）はできません。

| 交換の実行役 | OBO（ユーザーの代理） |
|---|---|
| `credential_injector`（native・egress） | ✗（ワークロード認証） |
| `ext_proc` / `ext_authz`（自作で token endpoint を叩く） | ✓ |
| gateway 製品（agentgateway など） | ✓（RFC 8693 を内蔵） |

OBO で交換するなら、egress の `ext_proc` か `ext_authz` に認可サーバーの token endpoint を叩かせます。

[Day 18](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d) と同じ、アダプタを1枚挟む形です。交換のたびに認可サーバーを呼ぶと遅いので、結果はユーザーと渡す相手の組ごとにキャッシュするのが定番です。

残るのは、**Envoy をどこに置くか**です。置き方には2方式あります。

### sidecar 方式：アプリと同じ Pod に置く

Envoy をアプリと同じ Pod（や同じホスト）に同居させ、そのアプリの出口を捕まえて交換します。[Day 18](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d) と同じ置き方で、**アプリの数だけ Envoy も1個ずつ**要ります。

<p align="center"><img src="images/sidecar.drawio.svg" alt="sidecar 方式。Service A・Service B という Pod の中に、それぞれアプリと Envoy が同居する。アプリの出ていく呼び出しは隣の Envoy に渡り、Envoy が認可サーバーに Token Exchange を頼んでから下流へ送る。アプリの数だけ Envoy も要る。" width="389"></p>
<p align="center"><b><i>図2：sidecar 方式 — アプリと同じ Pod に Envoy を同居</i></b></p>

### gateway 方式：独立の1台で束ねる

独立した Envoy を1台だけ立て、複数のアプリ（や下流）がそこを通ります。交換に加えて、ユーザーごとのトークンのキャッシュや集約まで、まとめて1台で受け持ちます。**アプリごとに Envoy を入れなくていい**のが大きいところ。

<p align="center"><img src="images/gateway.drawio.svg" alt="gateway 方式。複数のアプリが、独立して立つ1台の Envoy（gateway）に集まり、その Envoy が下流A・下流B へ振り分ける。gateway が認可サーバーに Token Exchange を頼み、交換・キャッシュ・集約を1台で受け持つ。アプリ側に Envoy は無い。" width="431"></p>
<p align="center"><b><i>図3：gateway 方式 — 独立の Envoy を1台で束ねる</i></b></p>

### gateway 方式で実装してみる

token exchange を頼むには、認可サーバーに登録した client secret（以下 secret）が要ります。sidecar だとアプリの数だけ secret を配ることになりますが、gateway なら1か所に置けば済みます。

## 作るもの

token exchange を初めて試した [Day 14](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) のラボに、**Envoy** と**交換アダプタ**を足します。あのときは、MCP サーバーが自分で認可サーバーに交換を頼んでいました。その仕事を、MCP と下流の間に立てた Envoy に移します。

動くサービスはこうなります。

- Keycloak：認可サーバー。token exchange（RFC 8693）の口を持つ。設定を少し変える（後述）。
- MCP：下流を呼ぶツール（`read_remote`）を持つ。今回、交換のコードは消す。
- Envoy（gateway）：MCP から下流へ出ていくリクエストを受けて、振り分ける。今回足すもの。
- 交換アダプタ：Envoy に呼ばれて、Keycloak に交換を頼む小さな Go サービス。今回足すもの。
- 下流 A・B・C：自分宛て（`aud`）のトークンだけ受け付ける API。[Day 14](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) のまま。

<p align="center"><img src="images/lab-arch.drawio.svg" alt="ラボの構成図（MCP と交換アダプタに Go ロゴ、Envoy と Keycloak にロゴ、Envoy は赤枠）。クライアント→alice のトークン（aud=mcp-server）→MCP（アプリ、トークンを付けたまま出すだけ）→① 下流を呼ぶ（トークンは aud=mcp-server のまま）→Envoy（中に ext_authz のカード『Authorization を差し替える』）。Envoy→② 交換を頼む→交換アダプタ（client secret とキャッシュを持つ）→③ token exchange（RFC 8693）→Keycloak（認可サーバー）。Envoy→④ 下流宛てのトークンに付け替えて流す→下流 A・B・C（それぞれ aud=downstream-a / b / c）。Envoy と交換アダプタは点線枠『gateway（今回足すもの。MCP の持ち物ではない）』で囲む。MCP から下流への直通の線は無い。" width="633"></p>
<p align="center"><b><i>図4：ラボの構成。Envoy が交換アダプタに頼み、下流宛てに付け替える</i></b></p>

入口のトークン検証は、[Day 14](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) と同じく MCP 自身がやります。[前回](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d)の jwt_authn や PDP は載せません。今回見たいのは出口だけなので、そこに絞ります。

### 出口を Envoy に通す

Envoy は、パスの先頭でどの下流かを見分けて振り分けます。

| MCP が叩く先 | Envoy が流す先 | 交換後の `aud` |
|---|---|---|
| `http://gateway:10001/a/...` | 下流 A | `downstream-a` |
| `http://gateway:10001/b/...` | 下流 B | `downstream-b` |
| `http://gateway:10001/c/...` | 下流 C | `downstream-c` |

### 交換を Envoy へ（ext_authz ＋ 交換アダプタ）

交換の役は、[前回](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d)と同じ ext_authz に任せます。

[前回](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d)の ext_authz は、PDP に「通していいか」を聞くだけでした。でも ext_authz にはもう1つ使い道があります。聞いた先が 200 と一緒に返したヘッダーを、元のリクエストに**上書きで**載せられます。

これを使って、`Authorization` を token exchange 後のトークンに丸ごと差し替えます。

```yaml
- name: envoy.filters.http.ext_authz
  typed_config:
    "@type": .../ext_authz.v3.ExtAuthz
    transport_api_version: V3
    http_service:
      server_uri: { uri: "http://exchanger:9300", cluster: exchanger, timeout: 3s }
      path_prefix: "/exchange"      # アダプタには /exchange/a/... の形で届く
      authorization_response:
        allowed_upstream_headers:   # アダプタが返したヘッダーで、元のリクエストを上書きする
          patterns: [{ exact: "authorization" }]
    allowed_headers:                # アダプタに渡すのは、届いたトークンだけ
      patterns: [{ exact: "authorization" }]
    failure_mode_allow: false       # 交換できなければ通さない（元のトークンのまま下流に流さない）
```

ext_authz 先に、token exchange をするアダプタが必要になります。主にこういう仕事をします。

```go
subject, ok := bearer(r.Header.Get("Authorization")) // MCP が運んできたユーザーのトークン
if !ok {
    x.deny(w, r, http.StatusUnauthorized, "", "no bearer token")
    return
}
aud, ok := x.audienceFor(r.URL.Path)                 // /exchange/a/... → downstream-a
if !ok {
    x.deny(w, r, http.StatusForbidden, "", "unknown destination")
    return
}

// ユーザー × 渡す相手ごとのキャッシュを引く。無ければ Keycloak の token endpoint に RFC 8693 で頼む
token, cached, err := x.tokenFor(subject, aud)
if err != nil {
    x.deny(w, r, http.StatusForbidden, aud, err.Error()) // 交換できなければ 403
    return
}

w.Header().Set("Authorization", "Bearer "+token)     // これが下流行きのリクエストに載る
w.WriteHeader(http.StatusOK)
```

キャッシュは、新しいトークンの期限まで持ちます。ただし元のトークンの期限は越えません。元が切れたあとも、キャッシュの1枚で通り続けるのは困るので。

`tokenFor` の奥にいる `exchange` の中身は、[Day 14](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) で MCP の中に書いた処理とほぼ同じです。コードが消えたわけではなく、アプリの外に引っ越しただけ。[前回](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d)の PDP アダプタと同じ形ですね。

`failure_mode_allow: false` は、[前回](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d)より意味が重くなります。交換アダプタが落ちたときに通してしまうと、ユーザーのトークンがそのまま下流に流れます。それは [Day 14](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) の横流しそのものです。

### 認可サーバーにも、gateway を教える

交換を頼む人が MCP から gateway に変わるので、Keycloak の設定も変わります。

- 交換を頼むクライアント：[Day 14](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) は `mcp-server`。今回は、新しく作った `gateway`。secret もこちらに移る。
- `mcp-server`：交換をしなくなったので、secret は持たない。`aud` の名札としてだけ残る。
- ユーザーのトークンの `aud`：`mcp-server` に加えて、`gateway` も入れる。

3つ目は、Keycloak が、交換を頼むクライアントが渡されたトークンの `aud` に入っていないと、交換を断るためです。認可サーバーには「gateway という登場人物がいる」と教える必要があります。

### アプリに残るもの

MCP から消えたのは、交換のコードと、交換用の secret と、認可サーバーの場所です。

残ったのは、トークンを運ぶ仕事です。交換にはユーザーのトークンが要るので、MCP は受け取ったトークンを、下流を呼ぶリクエストに付けて出さないといけません。Envoy は出ていくリクエストしか見ていないので、そこに載っていないものは交換できない。

「誰の代わりに呼ぶのか」を伝えるところまでは、アプリの仕事のままです。

### 実際に作ったもの

- https://github.com/kou1046/advent2026-mcp-authz/tree/main/days/12-19-token-exchange-to-envoy

## 試してみる

`make up` で7つのサービスを立ち上げ、`make exp` で alice としてログインして、MCP の `read_remote` で下流 A・B・C を読みます。

見たいのは、MCP が何もしていないのに、下流に届くトークンの `aud` が変わっていることです。

```
① alice：ログインする
  もらったトークン  aud=[mcp-server gateway account]  azp=seed

② そのトークンを、付け替えずに下流 A へ（gateway を通さない）
  下流 A を直接           → 401 ✗  A: unauthorized: aud does not include downstream-a

③ MCP の read_remote で下流 A・B・C を読む（MCP は付けたまま出すだけ）
  read_remote(a)     → 200 ✓  {"service":"A","data":"A の社内 API のレスポンス"}
  read_remote(b)     → 200 ✓  {"service":"B","data":"B のストレージの中身"}
  read_remote(c)     → 200 ✓  {"service":"C","data":"C のマイクロサービスの応答"}
  下流 A に届いたトークン  aud=downstream-a  azp=gateway  sub は alice のまま=true
  交換アダプタ：認可サーバーに頼んだ回数 +3 ／ キャッシュで済んだ回数 +0

④ もう一度、同じ3つを読む（キャッシュ）
  read_remote(a)     → 200 ✓  {"service":"A","data":"A の社内 API のレスポンス"}
  read_remote(b)     → 200 ✓  {"service":"B","data":"B のストレージの中身"}
  read_remote(c)     → 200 ✓  {"service":"C","data":"C のマイクロサービスの応答"}
  交換アダプタ：認可サーバーに頼んだ回数 +0 ／ キャッシュで済んだ回数 +3

⑤ gateway を直接叩く：トークン無し ／ 偽トークン
  トークン無し             → 401 ✗  gateway: token exchange refused: no bearer token
  偽トークン              → 403 ✗  gateway: token exchange refused: token endpoint 400 Bad Request: {"error":"invalid_request","error_description…
```

番号ごとに、構成図のどこが動いたのかを見ていきます。濃いところが、その番号で動いた部分です。

① は、ログインするだけ。もらったトークンは MCP 宛てです。`aud` に `gateway` も入っているのは、交換を断られないようにするためです（図5）。

<p align="center"><img src="images/exp-1-login.drawio.svg" alt="① の図。構成図のうち、クライアント（alice）と Keycloak だけが濃い。クライアントから Keycloak へ矢印『① ログインして、トークンをもらう（aud=mcp-server, gateway）』。MCP・gateway・下流は薄い。" width="740"></p>
<p align="center"><b><i>図5：① ログイン（クライアントと Keycloak だけ）</i></b></p>

② は、付け替えなしだとどうなるかの確認です。alice のトークンは MCP 宛てなので、`aud` を見る下流 A には通りません。401（図6）。ここまでは [Day 14](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) と同じです。

<p align="center"><img src="images/exp-2-direct.drawio.svg" alt="② の図。クライアント（alice）から、MCP も gateway も通らずに下流 A へ赤い矢印『② もらったトークンのまま、下流 A へ（aud=mcp-server, gateway）』。下流 A は赤枠で、下に『401 自分宛て（downstream-a）やない』。ほかは薄い。" width="740"></p>
<p align="center"><b><i>図6：② 付け替えずに下流 A へ → 401</i></b></p>

③ が今回の肝です。MCP は、同じトークンを付けたまま gateway に出します。MCP に token exchange させないのがポイント。

下流 A に届いたトークンを覗くと、`aud` が `downstream-a` になっています 🎉

MCP を出たときは `mcp-server` 宛てだったものが、届いたときには下流 A 宛てに変わっている。途中の gateway が付け替えたわけです（図7）。

<p align="center"><img src="images/exp-3-exchange.drawio.svg" alt="③ の図。構成図の全部が濃い。クライアント→read_remote(a / b / c)（aud=mcp-server, gateway）→MCP→トークンを付けたまま出す（aud=mcp-server, gateway のまま）→Envoy。Envoy の ext_authz が赤枠。Envoy→交換を頼む→交換アダプタ→token exchange ×3（相手ごとに1回ずつ）→Keycloak。Envoy から下流 A・B・C へ、赤字で『aud=downstream-a / b / c に付け替えて流す → 200』。" width="740"></p>
<p align="center"><b><i>図7：③ read_remote。gateway が下流宛てに付け替えて 200</i></b></p>

交換アダプタのログにも、そのまま出ています（抜粋して整形）。

```
/exchange/a/  from_aud=["gateway","mcp-server","account"]  to_aud=downstream-a  cached=false  status=200
/exchange/b/  from_aud=["gateway","mcp-server","account"]  to_aud=downstream-b  cached=false  status=200
/exchange/c/  from_aud=["gateway","mcp-server","account"]  to_aud=downstream-c  cached=false  status=200
```

相手ごとに1回ずつ、合わせて3回、認可サーバーまで頼みに行っています。検証のように「1回やれば全部に効く」とはいかず、渡す相手の数だけ交換が要る。

もう1つ、`azp` ですが、`gateway` になっています。[Day 14](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) では `mcp-server` でした。認可サーバーから見ると、交換を頼んだのは MCP ではなく gateway。`sub` は alice のままなので、「alice の代わりに、gateway が頼んだ」トークンということがわかります。

④ は、同じことをもう一度。

```
/exchange/a/  from_aud=["gateway","mcp-server","account"]  to_aud=downstream-a  cached=true  status=200
/exchange/b/  from_aud=["gateway","mcp-server","account"]  to_aud=downstream-b  cached=true  status=200
/exchange/c/  from_aud=["gateway","mcp-server","account"]  to_aud=downstream-c  cached=true  status=200
```

頼んだ回数は +0、キャッシュで済んだ回数が +3。認可サーバーまで行っていません（図8）。

<p align="center"><img src="images/exp-4-cache.drawio.svg" alt="④ の図。③ と同じ流れだが、Keycloak と、交換アダプタから Keycloak への矢印だけが薄い。交換アダプタは赤枠で『キャッシュから返す』。その下に赤字で『Keycloak には行かない。交換 +0 ／ キャッシュ +3』。下流 A・B・C には付け替えたトークンが届いて 200。" width="740"></p>
<p align="center"><b><i>図8：④ もう一度。キャッシュから返し、Keycloak には行かない</i></b></p>


⑤ は、交換できないものの扱いです。トークン無しは交換アダプタが 401、偽トークンは Keycloak が交換を断って 403。どちらも下流には出ていきません（図9）。

<p align="center"><img src="images/exp-5-refuse.drawio.svg" alt="⑤ の図。クライアント（alice）から、MCP を通らずに Envoy へ矢印『⑤ gateway を直接叩く（トークン無し ／ 偽トークン）』。Envoy→交換を頼む（赤）→交換アダプタ。赤字で『トークン無し → 401、偽トークン → 403』。交換アダプタ→Keycloak の矢印に『偽トークンは Keycloak が断る（Invalid token）』。Envoy の下に赤字で『下流には出さない』。MCP と下流 A・B・C は薄い。" width="740"></p>
<p align="center"><b><i>図9：⑤ 交換できないものは、下流に出さない</i></b></p>

### 交換アダプタを止めてみる

`failure_mode_allow: false` で ext_authz 先が落ちた時の挙動も見ておきます。`make outage` で交換アダプタを止めて、もう一度 `make exp`。

```
③ MCP の read_remote で下流 A・B・C を読む（MCP は付けたまま出すだけ）
  read_remote(a)     → 403 ✗
  read_remote(b)     → 403 ✗
  read_remote(c)     → 403 ✗
  交換アダプタ：認可サーバーに頼んだ回数 +0 ／ キャッシュで済んだ回数 +0
```

全部 403。Envoy は、交換アダプタに聞けないなら通しません。付け替え前のトークンが下流に流れることはない（図10）。

<p align="center"><img src="images/exp-outage.drawio.svg" alt="交換アダプタを止めたときの図。クライアント→read_remote(a / b / c)→MCP→トークンを付けたまま出す→Envoy までは濃い。Envoy から交換アダプタへの矢印は赤で『聞けない』、交換アダプタは薄い赤で『停止中』。Envoy の下に赤字で『下流には出さない → 403。付け替え前のトークンは流れない』。下流 A・B・C と Keycloak は薄い。" width="740"></p>
<p align="center"><b><i>図10：交換アダプタを止める。聞けないので通さない（403）</i></b></p>

ただ、下流 A・B・C はどれも元気なのに、交換アダプタ1つが落ちただけで、全部読めなくなりました。束ねたぶん、止まるときも束です。

### 剥がせたもの、残ったもの

| | [Day 14](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) | 今回 |
|---|---|---|
| 交換のコード | MCP | 交換アダプタ |
| 交換用の secret | MCP | 交換アダプタ |
| 認可サーバーの場所 | MCP が知っている | 交換アダプタが知っている |
| 下流の場所 | MCP が知っている | MCP は gateway だけ。下流は gateway が知っている |
| トークンを付けて出す | MCP | MCP（残った） |

MCP の中は、たしかに軽くなりました。残ったのは、トークンを付けて出す1行だけです。

## 感想

MCP の仕様は、受け取ったトークンをそのまま下流に流すことを[禁じています](https://modelcontextprotocol.io/specification/draft/basic/security_best_practices#token-passthrough)。下流を呼ぶなら、どこかで必ずトークンを付け替えないといけない。それなら、アプリに逐一書かずにインフラへ寄せられるのでは？というのが、今回の出発点でした。

愚直に考えて最初に浮かんだのは、図2 の sidecar 方式でした。

今日のラボではそれを1台に束ねて gateway 方式にしましたが、立つ場所は変わりません。どちらも MCP サーバーの後ろです。MCP サーバーが下流 API を呼ぶための、下流 API 向けの gateway でした。

ところで、色々調べていくうちに、MCP gateway というものに行き着きました。こちらは置き場所が違います。

MCP サーバーの後ろではなく、手前におく形です。クライアントが MCP サーバーを呼ぶための、MCP サーバー向けの gateway です（図11の中）。

MCP サーバーを書かずに、既存の API を gateway が tool に変換して見せる型もあります。この型では gateway が MCP サーバーを兼ねるので、すぐ後ろが下流 API です（図11の下）。

<p align="center"><img src="images/gateway-compare.drawio.svg" alt="3つの gateway の比較。上は今回のラボ：クライアント→MCP サーバー→gateway（交換、赤枠）→下流 API A・B。gateway から認可サーバーへ点線で Token Exchange。MCP サーバーが gateway を呼び、付け替わるのは MCP サーバー→下流 API のトークン。中は MCP gateway：クライアント→MCP gateway（検証・tool ごとの判定・交換、赤枠）→MCP サーバー A・B。MCP gateway から認可サーバーへ点線で Token Exchange。gateway が MCP サーバーを呼び、付け替わるのはクライアント→MCP サーバーのトークン。MCP サーバーの先の下流 API は点線のグレーで『ここの付け替えは、また別の話』。下は API を tool に変換する MCP gateway：クライアント→MCP gateway（検証・tool ごとの判定・交換＋API → tool の変換、赤枠）→下流 API A・B。MCP サーバーの箱は無い。gateway が MCP サーバーを兼ね、付け替わるのは gateway→下流 API のトークン。" width="623"></p>
<p align="center"><b><i>図11：3つの gateway — 下流 API 向け（今回）／MCP サーバー向け／API を tool に変換</i></b></p>

今回のものと、交換の仕組みは同じです。違うのは立つ場所と、付け替える区間です。

## 次回

今日の gateway は、MCP サーバーの後ろに立っていました。世の中の MCP gateway が立っているのは、手前です。

次回は、巷で話題の MCP gateway を自作してみましょう。今日の gateway を MCP サーバーの手前に移し、MCP サーバーを2台に増やして、token exchange に続けて、[Day 18](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d) で剥がした検証と PEP も同じ1台に寄せられるか試します。

## 参考文献

- [RFC 8693: OAuth 2.0 Token Exchange](https://www.rfc-editor.org/rfc/rfc8693.html)
- MCP 仕様（draft）：[Security Best Practices — Token Passthrough](https://modelcontextprotocol.io/specification/draft/basic/security_best_practices#token-passthrough)
- Envoy：[Credential injector](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/credential_injector_filter) ／ [External Authorization（ext_authz）](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/ext_authz_filter)
- Keycloak：[Configuring and using token exchange](https://www.keycloak.org/securing-apps/token-exchange)（standard token exchange と、`aud` の条件）
- agentgateway：[Token exchange](https://agentgateway.dev/docs/kubernetes/latest/documentation/security/backend-authn/token-exchange/) ／ [Token exchange for MCP servers](https://agentgateway.dev/docs/kubernetes/latest/documentation/security/backend-authn/token-exchange/mcp/)
- Amazon Bedrock AgentCore Gateway：[概要](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway.html) ／ [Set up outbound authorization for your gateway](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/gateway-outbound-auth.html)
- 本シリーズ：[Day 14 token exchange](https://qiita.com/kou1046/items/03c55661366e0f2ad3c3) ／ [Day 18 認可を Envoy に剥がす](https://qiita.com/kou1046/items/2b621d92507b2da8ba0d)
