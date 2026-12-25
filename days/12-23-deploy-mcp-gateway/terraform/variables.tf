# ユーザーが .envrc で渡すのは domain / honeycomb_api_key（＋任意で subdomain / region）だけ。
# AWS 資格は変数にしない（各自のシェルの AWS_PROFILE 等から）。

variable "region" {
  type        = string
  default     = "ap-northeast-1"
  description = "AWS リージョン。Cognito issuer / ACM / Hosted UI ドメインもこのリージョン。"
}

variable "domain" {
  type        = string
  description = "Cloudflare に載せた自分のドメイン（例：example.com）。MCP は <subdomain>.<domain> に出す。"
}

variable "subdomain" {
  type        = string
  default     = "mcp"
  description = "入口のサブドメイン。入口 URL は https://<subdomain>.<domain>/mcp。"
}

variable "vpc_cidr" {
  type        = string
  default     = "10.0.0.0/16"
  description = "VPC の CIDR。public×2・private×2 をここから切る。"
}

variable "image_tag" {
  type        = string
  default     = "latest"
  description = "ECS タスクが引く Go / 設定入りイメージのタグ。CI で push したタグに合わせる。"
}

variable "honeycomb_api_key" {
  type        = string
  sensitive   = true
  description = "Honeycomb の ingest キー。SSM(SecureString) に入れ、collector が secrets で読む。"
}
