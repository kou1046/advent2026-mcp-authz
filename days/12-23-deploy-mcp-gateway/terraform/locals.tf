# 変数（locals）と、それが参照する data はここに集める。

# 2 AZ ぶんのサブネットを張るための AZ 一覧。
data "aws_availability_zones" "available" {
  state = "available"
}

locals {
  name = "advent-mcp-gw" # 全リソースの名前の接頭辞

  hostname = "${var.subdomain}.${var.domain}" # 例：mcp.iwachan.dev
  mcp_url  = "https://${local.hostname}/mcp"  # canonical / aud(gateway) / resource（RFC 8707）

  azs = slice(data.aws_availability_zones.available.names, 0, 2) # 先頭 2 AZ だけ使う
}
