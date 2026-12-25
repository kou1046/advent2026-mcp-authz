# 実行基盤。Fargate クラスタ＋ Service Connect（名前解決）＋ 6 タスク定義／サービス。
#   envoy / adapter / aggregator / mcp-a / mcp-b / collector を private サブネットに置く。
#   名前（SC 名）で呼び合う。ALB に繋ぐのは envoy だけ。
#
# env / secret は CONTRACT の「各タスクの環境変数」どおり。ユーザーは触らない。

# Cognito から導くエンドポイント群（タスクに流す値）。
locals {
  issuer            = "https://cognito-idp.${var.region}.amazonaws.com/${aws_cognito_user_pool.this.id}"
  jwks_uri          = "${local.issuer}/.well-known/jwks.json"
  cognito_token_url = "https://${aws_cognito_user_pool_domain.this.domain}.auth.${var.region}.amazoncognito.com/oauth2/token"

  # Envoy が配る /.well-known/oauth-protected-resource の中身。
  resource_metadata = jsonencode({
    resource              = local.mcp_url
    authorization_servers = [local.issuer]
  })

  # 各 ECR リポジトリの image:tag を引くショートカット。
  image = { for k, r in aws_ecr_repository.this : k => "${r.repository_url}:${var.image_tag}" }
}

resource "aws_ecs_cluster" "this" {
  name = local.name
  setting {
    name  = "containerInsights"
    value = "enabled"
  }
  tags = { Name = local.name }
}

resource "aws_ecs_cluster_capacity_providers" "this" {
  cluster_name       = aws_ecs_cluster.this.name
  capacity_providers = ["FARGATE", "FARGATE_SPOT"]
  default_capacity_provider_strategy {
    capacity_provider = "FARGATE_SPOT" # 検証用。コスト優先（中断あり）
    weight            = 1
  }
}

# Service Connect の名前空間（この中で SC 名を引ける）。
resource "aws_service_discovery_http_namespace" "this" {
  name        = local.name
  description = "${local.name} service connect"
}

# ログはまとめて1つの log group に（awslogs ドライバ）。
resource "aws_cloudwatch_log_group" "this" {
  name              = "/ecs/${local.name}"
  retention_in_days = 14
  tags              = { Name = local.name }
}

# private サブネット＋部品ごとの SG を使い回すためのショートカット。
locals {
  subnets = aws_subnet.private[*].id
}

# ────────────────────────────────────────────────────────────
# Envoy（入口。ALB → 10000。aggregator / adapter / collector / Cognito JWKS を呼ぶ）
# ────────────────────────────────────────────────────────────
resource "aws_ecs_task_definition" "envoy" {
  family                   = "${local.name}-envoy"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = 256
  memory                   = 512

  # Apple Silicon でネイティブビルドするため Graviton(ARM64)。amd64 なら buildx/QEMU が要る。
  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = "ARM64"
  }
  execution_role_arn = aws_iam_role.execution.arn
  task_role_arn      = aws_iam_role.task["envoy"].arn

  container_definitions = jsonencode([{
    name         = "envoy"
    image        = local.image["envoy"]
    essential    = true
    portMappings = [{ name = "envoy", containerPort = 10000, protocol = "tcp" }]
    environment = [
      { name = "ISSUER_URL", value = local.issuer },
      { name = "JWKS_URI", value = local.jwks_uri },
      { name = "AUD", value = local.mcp_url },
      { name = "RESOURCE_METADATA", value = local.resource_metadata },
      { name = "OTEL_COLLECTOR", value = "collector:4317" },
    ]
    logConfiguration = {
      logDriver = "awslogs"
      options = {
        "awslogs-group"         = aws_cloudwatch_log_group.this.name
        "awslogs-region"        = var.region
        "awslogs-stream-prefix" = "envoy"
      }
    }
  }])

  tags = { Name = "${local.name}-envoy" }
}

resource "aws_ecs_service" "envoy" {
  name            = "envoy"
  cluster         = aws_ecs_cluster.this.id
  task_definition = aws_ecs_task_definition.envoy.arn
  desired_count   = 1

  # クラスタ既定に頼ると、ECS が live のサービスに strategy を埋め、config には無い状態になって
  # 毎回「削除＝強制再作成」の差分が出る。各サービスに明示して live と一致させる。
  capacity_provider_strategy {
    capacity_provider = "FARGATE_SPOT"
    weight            = 1
  }

  network_configuration {
    subnets          = local.subnets
    security_groups  = [aws_security_group.envoy.id]
    assign_public_ip = false
  }

  # Service Connect：クライアントとして名前（aggregator など）を引けるようにする。
  service_connect_configuration {
    enabled   = true
    namespace = aws_service_discovery_http_namespace.this.arn
  }

  # 入口だけ ALB のターゲットグループに繋ぐ。
  load_balancer {
    target_group_arn = aws_lb_target_group.envoy.arn
    container_name   = "envoy"
    container_port   = 10000
  }

  depends_on = [aws_lb_listener.https]
}

# ────────────────────────────────────────────────────────────
# adapter（ext_authz → AVP IsAuthorized。9200）
# ────────────────────────────────────────────────────────────
resource "aws_ecs_task_definition" "adapter" {
  family                   = "${local.name}-adapter"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = 256
  memory                   = 512

  # Apple Silicon でネイティブビルドするため Graviton(ARM64)。amd64 なら buildx/QEMU が要る。
  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = "ARM64"
  }
  execution_role_arn = aws_iam_role.execution.arn
  task_role_arn      = aws_iam_role.adapter.arn # IsAuthorized を持つ

  container_definitions = jsonencode([{
    name         = "adapter"
    image        = local.image["adapter"]
    essential    = true
    portMappings = [{ name = "adapter", containerPort = 9200, protocol = "tcp" }]
    environment = [
      { name = "ADDR", value = ":9200" },
      { name = "AVP_POLICY_STORE_ID", value = aws_verifiedpermissions_policy_store.this.id },
      { name = "AWS_REGION", value = var.region },
      { name = "OTEL_EXPORTER_OTLP_ENDPOINT", value = "http://collector:4318" },
      { name = "OTEL_SERVICE_NAME", value = "adapter" },
    ]
    logConfiguration = {
      logDriver = "awslogs"
      options = {
        "awslogs-group"         = aws_cloudwatch_log_group.this.name
        "awslogs-region"        = var.region
        "awslogs-stream-prefix" = "adapter"
      }
    }
  }])

  tags = { Name = "${local.name}-adapter" }
}

resource "aws_ecs_service" "adapter" {
  name            = "adapter"
  cluster         = aws_ecs_cluster.this.id
  task_definition = aws_ecs_task_definition.adapter.arn
  desired_count   = 1

  # クラスタ既定に頼ると、ECS が live のサービスに strategy を埋め、config には無い状態になって
  # 毎回「削除＝強制再作成」の差分が出る。各サービスに明示して live と一致させる。
  capacity_provider_strategy {
    capacity_provider = "FARGATE_SPOT"
    weight            = 1
  }

  network_configuration {
    subnets          = local.subnets
    security_groups  = [aws_security_group.adapter.id]
    assign_public_ip = false
  }

  service_connect_configuration {
    enabled   = true
    namespace = aws_service_discovery_http_namespace.this.arn
    service {
      port_name      = "adapter"
      discovery_name = "adapter"
      client_alias {
        dns_name = "adapter"
        port     = 9200
      }
    }
  }
}

# ────────────────────────────────────────────────────────────
# aggregator（集約 + Cognito token exchange。9400）
# ────────────────────────────────────────────────────────────
resource "aws_ecs_task_definition" "aggregator" {
  family                   = "${local.name}-aggregator"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = 256
  memory                   = 512

  # Apple Silicon でネイティブビルドするため Graviton(ARM64)。amd64 なら buildx/QEMU が要る。
  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = "ARM64"
  }
  execution_role_arn = aws_iam_role.execution.arn
  task_role_arn      = aws_iam_role.task["aggregator"].arn

  container_definitions = jsonencode([{
    name         = "aggregator"
    image        = local.image["aggregator"]
    essential    = true
    portMappings = [{ name = "aggregator", containerPort = 9400, protocol = "tcp" }]
    environment = [
      { name = "ADDR", value = ":9400" },
      { name = "BACKENDS", value = "a,http://mcp-a:9500/mcp,mcp-a;b,http://mcp-b:9500/mcp,mcp-b" },
      { name = "COGNITO_TOKEN_URL", value = local.cognito_token_url },
      { name = "COGNITO_CLIENT_ID", value = aws_cognito_user_pool_client.aggregator.id },
      { name = "OTEL_EXPORTER_OTLP_ENDPOINT", value = "http://collector:4318" },
      { name = "OTEL_SERVICE_NAME", value = "aggregator" },
    ]
    secrets = [
      { name = "COGNITO_CLIENT_SECRET", valueFrom = aws_ssm_parameter.aggregator_cognito_secret.arn },
    ]
    logConfiguration = {
      logDriver = "awslogs"
      options = {
        "awslogs-group"         = aws_cloudwatch_log_group.this.name
        "awslogs-region"        = var.region
        "awslogs-stream-prefix" = "aggregator"
      }
    }
  }])

  tags = { Name = "${local.name}-aggregator" }
}

resource "aws_ecs_service" "aggregator" {
  name            = "aggregator"
  cluster         = aws_ecs_cluster.this.id
  task_definition = aws_ecs_task_definition.aggregator.arn
  desired_count   = 1

  # クラスタ既定に頼ると、ECS が live のサービスに strategy を埋め、config には無い状態になって
  # 毎回「削除＝強制再作成」の差分が出る。各サービスに明示して live と一致させる。
  capacity_provider_strategy {
    capacity_provider = "FARGATE_SPOT"
    weight            = 1
  }

  network_configuration {
    subnets          = local.subnets
    security_groups  = [aws_security_group.aggregator.id]
    assign_public_ip = false
  }

  service_connect_configuration {
    enabled   = true
    namespace = aws_service_discovery_http_namespace.this.arn
    service {
      port_name      = "aggregator"
      discovery_name = "aggregator"
      client_alias {
        dns_name = "aggregator"
        port     = 9400
      }
    }
  }
}

# ────────────────────────────────────────────────────────────
# mcp-a（notes。9500、MCP_KIND=notes、aud=mcp-a）
# ────────────────────────────────────────────────────────────
resource "aws_ecs_task_definition" "mcp_a" {
  family                   = "${local.name}-mcp-a"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = 256
  memory                   = 512

  # Apple Silicon でネイティブビルドするため Graviton(ARM64)。amd64 なら buildx/QEMU が要る。
  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = "ARM64"
  }
  execution_role_arn = aws_iam_role.execution.arn
  task_role_arn      = aws_iam_role.task["mcp"].arn

  container_definitions = jsonencode([{
    name         = "mcp-a"
    image        = local.image["mcp"]
    essential    = true
    portMappings = [{ name = "mcp-a", containerPort = 9500, protocol = "tcp" }]
    environment = [
      { name = "ADDR", value = ":9500" },
      { name = "MCP_KIND", value = "notes" },
      { name = "MCP_AUD", value = "mcp-a" },
      { name = "MCP_NAME", value = "A" },
      { name = "ISS", value = local.issuer },
      { name = "OTEL_EXPORTER_OTLP_ENDPOINT", value = "http://collector:4318" },
      { name = "OTEL_SERVICE_NAME", value = "mcp-a" },
    ]
    logConfiguration = {
      logDriver = "awslogs"
      options = {
        "awslogs-group"         = aws_cloudwatch_log_group.this.name
        "awslogs-region"        = var.region
        "awslogs-stream-prefix" = "mcp-a"
      }
    }
  }])

  tags = { Name = "${local.name}-mcp-a" }
}

resource "aws_ecs_service" "mcp_a" {
  name            = "mcp-a"
  cluster         = aws_ecs_cluster.this.id
  task_definition = aws_ecs_task_definition.mcp_a.arn
  desired_count   = 1

  # クラスタ既定に頼ると、ECS が live のサービスに strategy を埋め、config には無い状態になって
  # 毎回「削除＝強制再作成」の差分が出る。各サービスに明示して live と一致させる。
  capacity_provider_strategy {
    capacity_provider = "FARGATE_SPOT"
    weight            = 1
  }

  network_configuration {
    subnets          = local.subnets
    security_groups  = [aws_security_group.mcp.id]
    assign_public_ip = false
  }

  service_connect_configuration {
    enabled   = true
    namespace = aws_service_discovery_http_namespace.this.arn
    service {
      port_name      = "mcp-a"
      discovery_name = "mcp-a"
      client_alias {
        dns_name = "mcp-a"
        port     = 9500
      }
    }
  }
}

# ────────────────────────────────────────────────────────────
# mcp-b（tasks。9500、MCP_KIND=tasks、aud=mcp-b）
# ────────────────────────────────────────────────────────────
resource "aws_ecs_task_definition" "mcp_b" {
  family                   = "${local.name}-mcp-b"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = 256
  memory                   = 512

  # Apple Silicon でネイティブビルドするため Graviton(ARM64)。amd64 なら buildx/QEMU が要る。
  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = "ARM64"
  }
  execution_role_arn = aws_iam_role.execution.arn
  task_role_arn      = aws_iam_role.task["mcp"].arn

  container_definitions = jsonencode([{
    name         = "mcp-b"
    image        = local.image["mcp"]
    essential    = true
    portMappings = [{ name = "mcp-b", containerPort = 9500, protocol = "tcp" }]
    environment = [
      { name = "ADDR", value = ":9500" },
      { name = "MCP_KIND", value = "tasks" },
      { name = "MCP_AUD", value = "mcp-b" },
      { name = "MCP_NAME", value = "B" },
      { name = "ISS", value = local.issuer },
      { name = "OTEL_EXPORTER_OTLP_ENDPOINT", value = "http://collector:4318" },
      { name = "OTEL_SERVICE_NAME", value = "mcp-b" },
    ]
    logConfiguration = {
      logDriver = "awslogs"
      options = {
        "awslogs-group"         = aws_cloudwatch_log_group.this.name
        "awslogs-region"        = var.region
        "awslogs-stream-prefix" = "mcp-b"
      }
    }
  }])

  tags = { Name = "${local.name}-mcp-b" }
}

resource "aws_ecs_service" "mcp_b" {
  name            = "mcp-b"
  cluster         = aws_ecs_cluster.this.id
  task_definition = aws_ecs_task_definition.mcp_b.arn
  desired_count   = 1

  # クラスタ既定に頼ると、ECS が live のサービスに strategy を埋め、config には無い状態になって
  # 毎回「削除＝強制再作成」の差分が出る。各サービスに明示して live と一致させる。
  capacity_provider_strategy {
    capacity_provider = "FARGATE_SPOT"
    weight            = 1
  }

  network_configuration {
    subnets          = local.subnets
    security_groups  = [aws_security_group.mcp.id]
    assign_public_ip = false
  }

  service_connect_configuration {
    enabled   = true
    namespace = aws_service_discovery_http_namespace.this.arn
    service {
      port_name      = "mcp-b"
      discovery_name = "mcp-b"
      client_alias {
        dns_name = "mcp-b"
        port     = 9500
      }
    }
  }
}

# ────────────────────────────────────────────────────────────
# collector（OTLP 受け 4317/4318 → Honeycomb）
# ────────────────────────────────────────────────────────────
resource "aws_ecs_task_definition" "collector" {
  family                   = "${local.name}-collector"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = 256
  memory                   = 512

  # Apple Silicon でネイティブビルドするため Graviton(ARM64)。amd64 なら buildx/QEMU が要る。
  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = "ARM64"
  }
  execution_role_arn = aws_iam_role.execution.arn
  task_role_arn      = aws_iam_role.task["collector"].arn

  container_definitions = jsonencode([{
    name      = "collector"
    image     = local.image["collector"] # config を焼いた otel contrib
    essential = true
    portMappings = [
      { name = "collector-grpc", containerPort = 4317, protocol = "tcp" },
      { name = "collector-http", containerPort = 4318, protocol = "tcp" },
    ]
    # config ファイルで ${HONEYCOMB_API_KEY} を参照する前提（焼いた config 側で env 展開）。
    secrets = [
      { name = "HONEYCOMB_API_KEY", valueFrom = aws_ssm_parameter.honeycomb_api_key.arn },
    ]
    logConfiguration = {
      logDriver = "awslogs"
      options = {
        "awslogs-group"         = aws_cloudwatch_log_group.this.name
        "awslogs-region"        = var.region
        "awslogs-stream-prefix" = "collector"
      }
    }
  }])

  tags = { Name = "${local.name}-collector" }
}

resource "aws_ecs_service" "collector" {
  name            = "collector"
  cluster         = aws_ecs_cluster.this.id
  task_definition = aws_ecs_task_definition.collector.arn
  desired_count   = 1

  # クラスタ既定に頼ると、ECS が live のサービスに strategy を埋め、config には無い状態になって
  # 毎回「削除＝強制再作成」の差分が出る。各サービスに明示して live と一致させる。
  capacity_provider_strategy {
    capacity_provider = "FARGATE_SPOT"
    weight            = 1
  }

  network_configuration {
    subnets          = local.subnets
    security_groups  = [aws_security_group.collector.id]
    assign_public_ip = false
  }

  # collector は 4317(gRPC) と 4318(HTTP) の両方を "collector:<port>" で引けるようにする。
  service_connect_configuration {
    enabled   = true
    namespace = aws_service_discovery_http_namespace.this.arn
    service {
      port_name      = "collector-grpc"
      discovery_name = "collector-grpc"
      client_alias {
        dns_name = "collector"
        port     = 4317
      }
    }
    service {
      port_name      = "collector-http"
      discovery_name = "collector-http"
      client_alias {
        dns_name = "collector"
        port     = 4318
      }
    }
  }
}
