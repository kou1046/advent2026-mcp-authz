# 12/10 個人用途の MCP なら WAF で十分。claude.ai の前に門番を並べてみる

記事：https://qiita.com/kou1046/items/e510a49470bbe8616261

OAuth なしの MCP サーバー（Day 2 のもの）を、自分のドメインのサブドメインで公開し、手前の Cloudflare に WAF のルールや Access を1つずつかけて、claude.ai から繋がるか・止まるかを見ます。MCP サーバー自身は何も確かめません。

## 動かす

Docker、make、Terraform と、Cloudflare に載せた自分のドメインが要ります。Day 2 の Quick Tunnel（`trycloudflare.com`）は、ドメインが自分のものではないので WAF のルールをかけられません。

```sh
cp .envrc.template .envrc  # API トークン・アカウント・自分のドメインを埋める
source .envrc              # direnv を使っているなら direnv allow でもいい
make gate                  # Cloudflare 側（トンネル・DNS）を立てる。守りはまだ置かない
make tunnel                # MCP サーバーと cloudflared を立ち上げて、自分のドメインに出す
make logs                  # 届いたリクエストのログ（合言葉が付いていたか、どの形か）
```

`make gate` が表示する `https://mcp.＜自分のドメイン＞/mcp` を、claude.ai のカスタムコネクターに「サインインなし」で登録します。

守りは `GATE` で切り替えます。

```sh
make gate GATE=header   # 試す①：WAF のカスタムルール。x-api-key が合言葉でなければブロック
make gate GATE=access   # 試す②：Access。サービストークンを Authorization 1本で受ける
make gate GATE=none     # 守りを外す
make check              # 外から合言葉なし・ありで叩いて、どこで止まるかを見る
```

claude.ai のヘッダー欄に入れる値は、Terraform の出力から取り出します。

```sh
terraform -chdir=deploy/cloudflare output -raw api_key                # 試す①：x-api-key を選んで入れる
terraform -chdir=deploy/cloudflare output -raw access_authorization   # 試す②：authorization を選んで入れる
```

試し終わったら、Cloudflare 側ごと片付けます。

```sh
make destroy   # トンネルを止めて、トンネル・DNS・WAF のルール・Access を消す
```

`.envrc`・`.env`・Terraform の状態ファイルには、API トークンや合言葉が入るので、リポジトリには入れません。

### 注意：ゾーンにほかの WAF カスタムルールがあるとき

WAF のカスタムルールの入れ物（ruleset）は、ゾーンに1つだけです。ほかのカスタムルールがすでにあるゾーンでは、`GATE=header` の作成がぶつかるか、既存のルールを置き換えてしまいます。その場合は Terraform を使わず、ダッシュボードの Security > WAF > カスタムルールに、次の式でブロックのルールを足してください。

```
(http.host eq "mcp.＜自分のドメイン＞" and not any(http.request.headers["x-api-key"][*] eq "＜合言葉＞"))
```

## 構成

<p align="center"><img src="../../docs/12-10-gatekeeper/images/architecture.drawio.svg" alt="claude.ai から MCP サーバーまでの構成" width="800"></p>

| パス | 中身 |
|---|---|
| `cmd/mcp/` | MCP サーバー本体（Day 2 のもの。届いた合言葉の有無と形をログに出す） |
| `internal/notes/` | メモの保存（メモリ） |
| `deploy/local/` | Docker Compose、手元で叩く smoke、外から叩く check |
| `deploy/cloudflare/` | Cloudflare 側の Terraform（トンネル・DNS・WAF のルール・Access） |
