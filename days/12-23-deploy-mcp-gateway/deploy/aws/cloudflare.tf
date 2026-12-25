# DNS は Cloudflare。ACM の検証 CNAME と、入口（hostname → ALB）の CNAME を作る。
#   どちらも proxied=false（DNS only）。
#   理由：claude.ai に見せる証明書は ACM（ALB が終端）。Cloudflare を proxied=true にすると
#         Cloudflare の証明書で TLS を終端してしまい、ACM の検証も ALB 直の TLS も噛み合わない。
#         なので Cloudflare は名前を引くだけに留め、トラフィックは ALB に素通しする。

data "cloudflare_zone" "this" {
  filter = { name = var.domain }
}

locals {
  zone_id = data.cloudflare_zone.this.id
}

# ── ACM の DNS 検証 CNAME ──
resource "cloudflare_dns_record" "acm_validation" {
  for_each = {
    for dvo in aws_acm_certificate.this.domain_validation_options :
    dvo.domain_name => {
      name  = dvo.resource_record_name
      type  = dvo.resource_record_type
      value = dvo.resource_record_value
    }
  }

  zone_id = local.zone_id
  name    = each.value.name
  type    = each.value.type
  content = each.value.value
  proxied = false # 検証レコードは素通し
  ttl     = 60
}

# ── 入口：hostname → ALB ──
resource "cloudflare_dns_record" "mcp" {
  zone_id = local.zone_id
  name    = local.hostname
  type    = "CNAME"
  content = aws_lb.this.dns_name
  proxied = false # ACM(ALB) の証明書を claude.ai に直接見せるため、Cloudflare は素通し
  ttl     = 60
}
