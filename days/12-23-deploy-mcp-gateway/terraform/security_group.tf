# セキュリティグループ。名前で呼べることと、呼んでいいことは別。
#   送信元に相手の SG を指定して、「その部品からだけ」を encode する（CONTRACT の秘密・認証の線）。
#   private タスクの外向き（NAT 経由の Cognito / AVP / Honeycomb）は egress all で許す。
#
#   ALB        ← インターネット:443
#   Envoy      ← ALB:10000
#   aggregator ← Envoy（9400）
#   adapter    ← Envoy（9200）
#   mcp-a/b    ← aggregator（9500）
#   collector  ← envoy/adapter/aggregator/mcp（4317/4318）

# ── ALB ──
resource "aws_security_group" "alb" {
  name   = "${local.name}-alb"
  vpc_id = aws_vpc.this.id
  tags   = { Name = "${local.name}-alb" }
}

resource "aws_vpc_security_group_ingress_rule" "alb_https" {
  security_group_id = aws_security_group.alb.id
  description       = "インターネットから HTTPS"
  cidr_ipv4         = "0.0.0.0/0"
  from_port         = 443
  to_port           = 443
  ip_protocol       = "tcp"
}

# HTTP は 443 へリダイレクトするためだけに開ける（alb.tf の listener 参照）
resource "aws_vpc_security_group_ingress_rule" "alb_http" {
  security_group_id = aws_security_group.alb.id
  description       = "インターネットから HTTP（443 へリダイレクト）"
  cidr_ipv4         = "0.0.0.0/0"
  from_port         = 80
  to_port           = 80
  ip_protocol       = "tcp"
}

resource "aws_vpc_security_group_egress_rule" "alb_all" {
  security_group_id = aws_security_group.alb.id
  description       = "ALB → Envoy（10000）。all で十分"
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "-1"
}

# ── Envoy（入口。ALB からだけ）──
resource "aws_security_group" "envoy" {
  name   = "${local.name}-envoy"
  vpc_id = aws_vpc.this.id
  tags   = { Name = "${local.name}-envoy" }
}

resource "aws_vpc_security_group_ingress_rule" "envoy_from_alb" {
  security_group_id            = aws_security_group.envoy.id
  description                  = "ALB からだけ 10000（ingress）"
  referenced_security_group_id = aws_security_group.alb.id
  from_port                    = 10000
  to_port                      = 10000
  ip_protocol                  = "tcp"
}

resource "aws_vpc_security_group_egress_rule" "envoy_all" {
  security_group_id = aws_security_group.envoy.id
  description       = "aggregator/adapter/collector＋NAT 経由の Cognito JWKS へ"
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "-1"
}

# ── aggregator（Envoy からだけ 9400）──
resource "aws_security_group" "aggregator" {
  name   = "${local.name}-aggregator"
  vpc_id = aws_vpc.this.id
  tags   = { Name = "${local.name}-aggregator" }
}

resource "aws_vpc_security_group_ingress_rule" "aggregator_from_envoy" {
  security_group_id            = aws_security_group.aggregator.id
  description                  = "Envoy からだけ 9400"
  referenced_security_group_id = aws_security_group.envoy.id
  from_port                    = 9400
  to_port                      = 9400
  ip_protocol                  = "tcp"
}

resource "aws_vpc_security_group_egress_rule" "aggregator_all" {
  security_group_id = aws_security_group.aggregator.id
  description       = "mcp-a/b/collector＋NAT 経由の Cognito token exchange へ"
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "-1"
}

# ── adapter（Envoy からだけ 9200）──
resource "aws_security_group" "adapter" {
  name   = "${local.name}-adapter"
  vpc_id = aws_vpc.this.id
  tags   = { Name = "${local.name}-adapter" }
}

resource "aws_vpc_security_group_ingress_rule" "adapter_from_envoy" {
  security_group_id            = aws_security_group.adapter.id
  description                  = "Envoy（ext_authz）からだけ 9200"
  referenced_security_group_id = aws_security_group.envoy.id
  from_port                    = 9200
  to_port                      = 9200
  ip_protocol                  = "tcp"
}

resource "aws_vpc_security_group_egress_rule" "adapter_all" {
  security_group_id = aws_security_group.adapter.id
  description       = "collector＋NAT 経由の Verified Permissions へ"
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "-1"
}

# ── mcp-a / mcp-b（aggregator からだけ 9500。SG は共用）──
resource "aws_security_group" "mcp" {
  name   = "${local.name}-mcp"
  vpc_id = aws_vpc.this.id
  tags   = { Name = "${local.name}-mcp" }
}

resource "aws_vpc_security_group_ingress_rule" "mcp_from_aggregator" {
  security_group_id            = aws_security_group.mcp.id
  description                  = "aggregator からだけ 9500"
  referenced_security_group_id = aws_security_group.aggregator.id
  from_port                    = 9500
  to_port                      = 9500
  ip_protocol                  = "tcp"
}

resource "aws_vpc_security_group_egress_rule" "mcp_all" {
  security_group_id = aws_security_group.mcp.id
  description       = "collector＋NAT 経由の Cognito JWKS へ"
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "-1"
}

# ── collector（envoy/adapter/aggregator/mcp から 4317/4318）──
resource "aws_security_group" "collector" {
  name   = "${local.name}-collector"
  vpc_id = aws_vpc.this.id
  tags   = { Name = "${local.name}-collector" }
}

# 送信元 SG × ポート（4317 gRPC / 4318 HTTP）の組を for_each で開ける
locals {
  collector_sources = {
    envoy      = aws_security_group.envoy.id
    adapter    = aws_security_group.adapter.id
    aggregator = aws_security_group.aggregator.id
    mcp        = aws_security_group.mcp.id
  }
  collector_ports = [4317, 4318]
  collector_rules = {
    for pair in setproduct(keys(local.collector_sources), local.collector_ports) :
    "${pair[0]}-${pair[1]}" => { src = local.collector_sources[pair[0]], port = pair[1] }
  }
}

resource "aws_vpc_security_group_ingress_rule" "collector_otlp" {
  for_each                     = local.collector_rules
  security_group_id            = aws_security_group.collector.id
  description                  = "OTLP ${each.key}"
  referenced_security_group_id = each.value.src
  from_port                    = each.value.port
  to_port                      = each.value.port
  ip_protocol                  = "tcp"
}

resource "aws_vpc_security_group_egress_rule" "collector_all" {
  security_group_id = aws_security_group.collector.id
  description       = "NAT 経由の Honeycomb へ"
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "-1"
}
