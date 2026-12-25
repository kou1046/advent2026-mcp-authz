# issuer・登録・交換を1つで持つ Cognito ユーザープール。
#   resource server（＝aud 値）：gateway / mcp-a / mcp-b、どれも scope invoke。
#   アプリクライアント：claude（claude.ai が使う、auth code+PKCE）／ aggregator（token exchange 用）。
#   ユーザー：alice（全部 OK）／ bob（b__add_task だけ不許可）。cognito:username を Cedar の principal に使う。
#
# 注意：token exchange は Essentials/Plus プランが要る。下の aggregator クライアントの
#       token-exchange grant 有効化は、provider がまだ素直に持たないので TODO を参照。

# Hosted UI ドメインの prefix（グローバルで一意）。advent-mcp-gw-<rand>。
resource "random_string" "cognito_domain" {
  length  = 8
  lower   = true
  upper   = false
  numeric = true
  special = false
}

resource "aws_cognito_user_pool" "this" {
  name = local.name

  # ユーザー名ベースでログイン（cognito:username = alice/bob）。
  username_configuration {
    case_sensitive = false
  }

  password_policy {
    minimum_length    = 12
    require_lowercase = true
    require_uppercase = true
    require_numbers   = true
    require_symbols   = true
  }

  # token exchange は Essentials/Plus が要る（CONTRACT）。TF で明示しておく。
  user_pool_tier = "ESSENTIALS"

  # トークン生成時に mcp-a/invoke・mcp-b/invoke をアクセストークンへ注入する（lambda.tf）。
  # V2_0 でアクセストークンのスコープを編集できる（Essentials 以上）。
  lambda_config {
    pre_token_generation_config {
      lambda_arn     = aws_lambda_function.pretoken.arn
      lambda_version = "V2_0"
    }
  }

  # alice/bob 用に email 属性は任意（必須にしない）。
  schema {
    name                     = "email"
    attribute_data_type      = "String"
    required                 = false
    mutable                  = true
    developer_only_attribute = false
    string_attribute_constraints {
      min_length = 0
      max_length = 2048
    }
  }

  tags = { Name = local.name }
}

resource "aws_cognito_user_pool_domain" "this" {
  domain       = "${local.name}-${random_string.cognito_domain.result}"
  user_pool_id = aws_cognito_user_pool.this.id
  # token exchange は Managed Login ドメインが要る（classic hosted UI は /oauth2/token の交換に非対応）。
  managed_login_version = 2
}

# ── resource server（識別子＝aud 値）──

# gateway：識別子＝入口 URL。claude.ai が resource に送る値＝これ。Envoy の期待 aud＝これ。
resource "aws_cognito_resource_server" "gateway" {
  identifier   = local.mcp_url
  name         = "gateway"
  user_pool_id = aws_cognito_user_pool.this.id

  scope {
    scope_name        = "invoke"
    scope_description = "invoke the gateway"
  }
}

# mcp-a：交換後の aud。
resource "aws_cognito_resource_server" "mcp_a" {
  identifier   = local.mcp_a_aud
  name         = "mcp-a"
  user_pool_id = aws_cognito_user_pool.this.id

  scope {
    scope_name        = "invoke"
    scope_description = "invoke mcp-a"
  }
}

# mcp-b：交換後の aud。
resource "aws_cognito_resource_server" "mcp_b" {
  identifier   = local.mcp_b_aud
  name         = "mcp-b"
  user_pool_id = aws_cognito_user_pool.this.id

  scope {
    scope_name        = "invoke"
    scope_description = "invoke mcp-b"
  }
}

# ── アプリクライアント ──

# claude：confidential（secret 生成）、auth code + PKCE。callback は claude.ai。
#   許可スコープ＝gateway/invoke ＋ openid。id/secret は claude.ai に手入力（output）。
resource "aws_cognito_user_pool_client" "claude" {
  name         = "claude"
  user_pool_id = aws_cognito_user_pool.this.id

  generate_secret = true

  allowed_oauth_flows_user_pool_client = true
  allowed_oauth_flows                  = ["code"]
  # claude.ai は openid 以外に標準 OIDC scope（email/profile/phone）も要求する。
  # 許可しないと Cognito が invalid_scope を返し、claude.ai 側で「接続拒否」になる。
  allowed_oauth_scopes = [
    "openid",
    "email",
    "profile",
    "phone",
    "${aws_cognito_resource_server.gateway.identifier}/invoke", # = https://<host>/mcp/invoke
  ]

  callback_urls                = ["https://claude.ai/api/mcp/auth_callback"]
  supported_identity_providers = ["COGNITO"]

  # auth code + PKCE。明示フローは SRP を有効化（Hosted UI ログイン用）。
  explicit_auth_flows = ["ALLOW_USER_SRP_AUTH", "ALLOW_REFRESH_TOKEN_AUTH"]

  # PKCE は Hosted UI の auth code フローで既定。別途フラグは不要。

  depends_on = [
    aws_cognito_resource_server.gateway,
  ]
}

# aggregator：confidential（secret 生成）。token exchange で mcp-a / mcp-b 宛てを取る。
#   id/secret は SSM に入れて aggregator タスクが読む（ssm.tf）。
resource "aws_cognito_user_pool_client" "aggregator" {
  name         = "aggregator"
  user_pool_id = aws_cognito_user_pool.this.id

  generate_secret = true

  allowed_oauth_flows_user_pool_client = true
  # 交換先の aud を取れるよう、mcp-a / mcp-b のスコープを許可しておく。
  allowed_oauth_scopes = [
    "${aws_cognito_resource_server.mcp_a.identifier}/invoke",
    "${aws_cognito_resource_server.mcp_b.identifier}/invoke",
  ]
  # token exchange 用。client_credentials を土台に置く（交換の client 認証に使う）。
  allowed_oauth_flows = ["client_credentials"]

  # token exchange（RFC 8693）の認証フロー ALLOW_TOKEN_EXCHANGE_IMPERSONATION は、
  # aws provider 5.x が explicit_auth_flows の enum に持たず validate が弾く。
  # そこで apply 後に CLI/コンソールで付け、ここでは ignore_changes で Terraform に上書きさせない。
  explicit_auth_flows = ["ALLOW_REFRESH_TOKEN_AUTH"]

  lifecycle {
    ignore_changes = [explicit_auth_flows]
  }

  depends_on = [
    aws_cognito_resource_server.mcp_a,
    aws_cognito_resource_server.mcp_b,
  ]
}

# ── ユーザー（alice / bob）──
# パスワードは random_password で生成し permanent 設定（aws_cognito_user の password＝永続）。

resource "random_password" "alice" {
  length           = 20
  special          = true
  override_special = "!@#$%^&*"
}

resource "random_password" "bob" {
  length           = 20
  special          = true
  override_special = "!@#$%^&*"
}

resource "aws_cognito_user" "alice" {
  user_pool_id   = aws_cognito_user_pool.this.id
  username       = "alice"
  password       = random_password.alice.result # 永続パスワード（temporary ではない）
  message_action = "SUPPRESS"                   # 招待メールを送らない
}

resource "aws_cognito_user" "bob" {
  user_pool_id   = aws_cognito_user_pool.this.id
  username       = "bob"
  password       = random_password.bob.result
  message_action = "SUPPRESS"
}
