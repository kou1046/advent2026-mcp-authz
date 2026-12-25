# apply 後に要る値。claude.ai への手入力（client id/secret）、ログイン用（alice/bob のパスワード）など。

output "mcp_url" {
  description = "入口 URL。claude.ai の MCP サーバー欄に入れる。"
  value       = local.mcp_url
}

output "cognito_hosted_ui_domain" {
  description = "Hosted UI のドメイン（https://<this>.auth.<region>.amazoncognito.com）。"
  value       = aws_cognito_user_pool_domain.this.domain
}

output "cognito_issuer" {
  description = "Cognito の issuer。"
  value       = local.issuer
}

output "claude_client_id" {
  description = "claude.ai に入れる client_id。"
  value       = aws_cognito_user_pool_client.claude.id
}

output "claude_client_secret" {
  description = "claude.ai に入れる client_secret。"
  value       = aws_cognito_user_pool_client.claude.client_secret
  sensitive   = true
}

output "alice_password" {
  description = "alice のログインパスワード。"
  value       = random_password.alice.result
  sensitive   = true
}

output "bob_password" {
  description = "bob のログインパスワード。"
  value       = random_password.bob.result
  sensitive   = true
}

output "alb_dns_name" {
  description = "ALB の DNS 名（Cloudflare の CNAME が指す先）。"
  value       = aws_lb.this.dns_name
}
