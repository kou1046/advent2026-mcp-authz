# 秘密は SSM Parameter Store（SecureString）に入れ、タスク定義の secrets で参照する。
#   - Honeycomb の ingest キー（collector が読む）
#   - aggregator が使う Cognito クライアントシークレット（aggregator が読む）

resource "aws_ssm_parameter" "honeycomb_api_key" {
  name        = "/${local.name}/honeycomb-api-key"
  type        = "SecureString"
  value       = var.honeycomb_api_key
  description = "Honeycomb ingest key（collector が OTLP exporter で使う）"
  tags        = { Name = "${local.name}-honeycomb" }
}

resource "aws_ssm_parameter" "aggregator_cognito_secret" {
  name        = "/${local.name}/aggregator-cognito-client-secret"
  type        = "SecureString"
  value       = aws_cognito_user_pool_client.aggregator.client_secret
  description = "aggregator が token exchange の client 認証に使う Cognito client secret"
  tags        = { Name = "${local.name}-aggregator-secret" }
}
