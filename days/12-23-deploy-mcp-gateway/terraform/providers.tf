# Day 23：Day 20 で自作した MCP gateway を AWS に出す。
#   claude.ai → ALB(443, ACM) → Envoy(10000) → 集約サーバー(9400) → MCP notes/tasks(9500)
#                                      └─(ext_authz)→ アダプタ(9200) → Verified Permissions
#   各部品 → OTLP → OTel コレクター → Honeycomb。Cognito / AVP / Honeycomb は NAT 経由で外へ。
#
# apply はユーザーが最後に行う（ここでは plan / apply しない）。AWS 資格はシェルの AWS_PROFILE から。
# Cloudflare は CLOUDFLARE_API_TOKEN（.envrc）から。詳細は CONTRACT.md を参照。

terraform {
  required_version = ">= 1.14"
  required_providers {
    aws        = { source = "hashicorp/aws", version = "~> 5.80" }
    cloudflare = { source = "cloudflare/cloudflare", version = "~> 5.29" }
    random     = { source = "hashicorp/random", version = "~> 3.7" }
  }
}

provider "aws" {
  region = var.region
  # 資格は .tf に書かない。シェルの AWS_PROFILE / SSO セッションから読む（aws sso login）。

  default_tags {
    tags = {
      ManagedBy = "Terraform"
      Project   = "advent2026-mcp-authz"
      Day       = "23"
    }
  }
}

provider "cloudflare" {} # CLOUDFLARE_API_TOKEN を読む
