# MCP サーバーの手前の Cloudflare 側を、まとめて立てる。
#   名前付きトンネル → mcp.＜自分のドメイン＞ → 手元の mcp:8080
# その前に置く守りを var.gate で1つ選ぶ。
#   none   … 何も置かない（素の状態）
#   header … WAF のカスタムルール：x-api-key が合言葉でなければブロック（試す①）
#   access … Access：サービストークンを Authorization 1本で受ける（試す②）
#
# API トークンとアカウント・ゾーンは .envrc から環境変数で渡す（.envrc.template を参照）。

terraform {
  required_version = ">= 1.14"
  required_providers {
    cloudflare = { source = "cloudflare/cloudflare", version = "~> 5.29" }
    random     = { source = "hashicorp/random", version = "~> 3.7" }
  }
}

provider "cloudflare" {} # CLOUDFLARE_API_TOKEN を読む

variable "account_id" { type = string }

variable "domain" {
  type        = string
  description = "Cloudflare に載せた自分のドメイン（例：example.com）。MCP サーバーは mcp.＜ドメイン＞ に出す"
}

data "cloudflare_zone" "this" {
  filter = { name = var.domain }
}

locals {
  zone_id  = data.cloudflare_zone.this.id
  hostname = "mcp.${var.domain}"
}

variable "gate" {
  type    = string
  default = "none"
  validation {
    condition     = contains(["none", "header", "access"], var.gate)
    error_message = "gate は none・header・access のどれか。"
  }
}

# ── トンネル ──

resource "cloudflare_zero_trust_tunnel_cloudflared" "mcp" {
  account_id = var.account_id
  name       = "advent-mcp-gatekeeper"
  config_src = "cloudflare"
}

resource "cloudflare_zero_trust_tunnel_cloudflared_config" "mcp" {
  account_id = var.account_id
  tunnel_id  = cloudflare_zero_trust_tunnel_cloudflared.mcp.id
  config = {
    ingress = [
      { hostname = local.hostname, service = "http://mcp:8080" },
      { service = "http_status:404" },
    ]
  }
}

resource "cloudflare_dns_record" "mcp" {
  zone_id = local.zone_id
  name    = local.hostname
  type    = "CNAME"
  content = "${cloudflare_zero_trust_tunnel_cloudflared.mcp.id}.cfargotunnel.com"
  proxied = true
  ttl     = 1
}

data "cloudflare_zero_trust_tunnel_cloudflared_token" "mcp" {
  account_id = var.account_id
  tunnel_id  = cloudflare_zero_trust_tunnel_cloudflared.mcp.id
}

# ── 試す①：WAF のカスタムルール（秘密のヘッダー）──
# 注意：カスタムルールの入れ物（ruleset）はゾーンに1つだけ。ほかのルールがすでにあるゾーンでは、
# 作成がぶつかるか、既存のルールを置き換えてしまう。その場合はダッシュボードで足すこと（README 参照）。

resource "random_password" "api_key" {
  length  = 48
  special = false
}

resource "cloudflare_ruleset" "waf" {
  count   = var.gate == "header" ? 1 : 0
  zone_id = local.zone_id
  name    = "advent-mcp-gatekeeper"
  kind    = "zone"
  phase   = "http_request_firewall_custom"
  rules = [{
    description = "x-api-key が合言葉でなければ、MCP サーバーの手前で止める"
    action      = "block"
    expression  = "(http.host eq \"${local.hostname}\" and not any(http.request.headers[\"x-api-key\"][*] eq \"${random_password.api_key.result}\"))"
    enabled     = true
  }]
}

# ── 試す②：Access（サービストークン）──

resource "cloudflare_zero_trust_access_service_token" "claude" {
  count      = var.gate == "access" ? 1 : 0
  account_id = var.account_id
  name       = "advent-mcp-gatekeeper-claude"
}

resource "cloudflare_zero_trust_access_policy" "service" {
  count      = var.gate == "access" ? 1 : 0
  account_id = var.account_id
  name       = "advent-mcp-gatekeeper-service"
  decision   = "non_identity" # 人ではなく、サービストークンを見る
  include = [{
    service_token = { token_id = cloudflare_zero_trust_access_service_token.claude[0].id }
  }]
}

resource "cloudflare_zero_trust_access_application" "mcp" {
  count      = var.gate == "access" ? 1 : 0
  account_id = var.account_id
  name       = "advent-mcp-gatekeeper"
  type       = "self_hosted"
  domain     = local.hostname
  policies = [{
    id         = cloudflare_zero_trust_access_policy.service[0].id
    precedence = 1
  }]
  # claude.ai のヘッダー欄は名前が選択式で CF-Access-Client-Id / -Secret を送れないので、
  # サービストークンを Authorization 1本で受け取る。
  read_service_tokens_from_header = "Authorization"
}

# ── 出力 ──

output "mcp_url" {
  value = "https://${local.hostname}/mcp"
}

output "tunnel_token" {
  value     = data.cloudflare_zero_trust_tunnel_cloudflared_token.mcp.token
  sensitive = true
}

output "api_key" {
  description = "試す①：claude.ai のヘッダー欄で x-api-key を選んで入れる値"
  value       = random_password.api_key.result
  sensitive   = true
}

output "access_client_id" {
  value = var.gate == "access" ? cloudflare_zero_trust_access_service_token.claude[0].client_id : ""
}

output "access_client_secret" {
  value     = var.gate == "access" ? cloudflare_zero_trust_access_service_token.claude[0].client_secret : ""
  sensitive = true
}

output "access_authorization" {
  description = "試す②：claude.ai のヘッダー欄で authorization を選んで入れる値"
  value = var.gate == "access" ? jsonencode({
    "cf-access-client-id"     = cloudflare_zero_trust_access_service_token.claude[0].client_id
    "cf-access-client-secret" = cloudflare_zero_trust_access_service_token.claude[0].client_secret
  }) : ""
  sensitive = true
}
