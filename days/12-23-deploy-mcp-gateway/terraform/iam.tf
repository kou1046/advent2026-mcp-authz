# IAM。実行ロール（ECR pull / logs / SSM 読み）は全タスク共用。
#   タスクロールは部品ごと。アダプタだけ Verified Permissions の IsAuthorized を持つ。
#   （aggregator → Cognito は IAM ではなく client id/secret なので、タスクロールは最小のまま。）

data "aws_iam_policy_document" "ecs_assume" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["ecs-tasks.amazonaws.com"]
    }
  }
}

# ── 実行ロール（ECS エージェントが使う：イメージ pull・ログ・secrets 取得）──
resource "aws_iam_role" "execution" {
  name               = "${local.name}-execution"
  assume_role_policy = data.aws_iam_policy_document.ecs_assume.json
  tags               = { Name = "${local.name}-execution" }
}

# ECR pull / CloudWatch Logs は AWS 管理ポリシーで足りる。
resource "aws_iam_role_policy_attachment" "execution_managed" {
  role       = aws_iam_role.execution.name
  policy_arn = "arn:aws:iam::aws:policy/service-role/AmazonECSTaskExecutionRolePolicy"
}

# secrets（SSM SecureString）の読み取りを実行ロールに追加。
data "aws_iam_policy_document" "execution_ssm" {
  statement {
    actions = ["ssm:GetParameters", "ssm:GetParameter"]
    resources = [
      aws_ssm_parameter.honeycomb_api_key.arn,
      aws_ssm_parameter.aggregator_cognito_secret.arn,
    ]
  }
}

resource "aws_iam_role_policy" "execution_ssm" {
  name   = "${local.name}-execution-ssm"
  role   = aws_iam_role.execution.id
  policy = data.aws_iam_policy_document.execution_ssm.json
}

# ── アダプタのタスクロール（Verified Permissions IsAuthorized）──
resource "aws_iam_role" "adapter" {
  name               = "${local.name}-adapter"
  assume_role_policy = data.aws_iam_policy_document.ecs_assume.json
  tags               = { Name = "${local.name}-adapter" }
}

data "aws_iam_policy_document" "adapter_avp" {
  statement {
    actions   = ["verifiedpermissions:IsAuthorized"]
    resources = [aws_verifiedpermissions_policy_store.this.arn]
  }
}

resource "aws_iam_role_policy" "adapter_avp" {
  name   = "${local.name}-adapter-avp"
  role   = aws_iam_role.adapter.id
  policy = data.aws_iam_policy_document.adapter_avp.json
}

# ── そのほかの部品のタスクロール（最小。SSM 等は実行ロール側で済む）──
# envoy / aggregator / mcp / collector は AWS API を直接叩かないので、空のタスクロールでよい。
resource "aws_iam_role" "task" {
  for_each           = toset(["envoy", "aggregator", "mcp", "collector"])
  name               = "${local.name}-task-${each.key}"
  assume_role_policy = data.aws_iam_policy_document.ecs_assume.json
  tags               = { Name = "${local.name}-task-${each.key}" }
}
