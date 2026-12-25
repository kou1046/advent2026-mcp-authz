# Pre-Token-Generation Lambda（cmd/pretoken）。
#   Cognito がユーザーのトークンを作る瞬間に呼ばれ、アクセストークンへ
#   mcp-a/invoke・mcp-b/invoke スコープを足す。
#   これが無いと、ゲートウェイ用トークン（aud=gateway）は gateway/invoke しか持てず
#   （mcp-a/invoke は authorize で invalid_target）、集約サーバーの token exchange
#   （aud を mcp-a / mcp-b に付け替える）が「要求スコープが subject に無い」で失敗する。
#
# zip は `make lambda` が build/pretoken.zip に作る。apply の前に回す。

data "aws_iam_policy_document" "pretoken_assume" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["lambda.amazonaws.com"]
    }
  }
}

resource "aws_iam_role" "pretoken" {
  name               = "${local.name}-pretoken"
  assume_role_policy = data.aws_iam_policy_document.pretoken_assume.json
}

# CloudWatch Logs への書き込みだけ（最小権限）。
resource "aws_iam_role_policy_attachment" "pretoken_logs" {
  role       = aws_iam_role.pretoken.name
  policy_arn = "arn:aws:iam::aws:policy/service-role/AWSLambdaBasicExecutionRole"
}

resource "aws_lambda_function" "pretoken" {
  function_name    = "${local.name}-pretoken"
  role             = aws_iam_role.pretoken.arn
  runtime          = "provided.al2023" # Go は custom runtime（bootstrap）
  handler          = "bootstrap"
  architectures    = ["arm64"]
  filename         = "${path.module}/../build/pretoken.zip"
  source_code_hash = filebase64sha256("${path.module}/../build/pretoken.zip")
  timeout          = 5

  environment {
    variables = {
      # resource server そのものを参照すると user_pool と循環するので local 値を使う。
      SCOPES_TO_ADD = "${local.mcp_a_aud}/invoke,${local.mcp_b_aud}/invoke"
    }
  }
}

# Cognito がこの Lambda を呼べるように許可する。
resource "aws_lambda_permission" "pretoken_cognito" {
  statement_id  = "AllowCognitoInvoke"
  action        = "lambda:InvokeFunction"
  function_name = aws_lambda_function.pretoken.function_name
  principal     = "cognito-idp.amazonaws.com"
  source_arn    = aws_cognito_user_pool.this.arn
}
