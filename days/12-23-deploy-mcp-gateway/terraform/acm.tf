# ALB が claude.ai に見せる証明書。DNS 検証（CNAME は Cloudflare 側に作る＝cloudflare.tf）。
#   claude.ai は Cloudflare を素通し（proxied=false）で ALB に直接くるので、ACM の証明書が要る。

resource "aws_acm_certificate" "this" {
  domain_name       = local.hostname
  validation_method = "DNS"

  lifecycle {
    create_before_destroy = true
  }

  tags = { Name = local.name }
}

# 検証 CNAME（aws_acm_certificate.this.domain_validation_options）は cloudflare.tf で Cloudflare に作る。
# その検証レコードが引けるまで待ってから「検証済み」にする。
resource "aws_acm_certificate_validation" "this" {
  certificate_arn         = aws_acm_certificate.this.arn
  validation_record_fqdns = [for r in cloudflare_dns_record.acm_validation : r.name]
}
