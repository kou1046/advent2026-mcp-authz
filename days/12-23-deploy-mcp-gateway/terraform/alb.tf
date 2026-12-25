# 入口。public サブネットに ALB を置き、443(ACM) で受けて Envoy のタスク(10000)へ流す。
#   外から見えるのは ALB だけ。ターゲットは ECS の Envoy タスク（ip ターゲット）。

resource "aws_lb" "this" {
  name               = local.name
  load_balancer_type = "application"
  internal           = false
  security_groups    = [aws_security_group.alb.id]
  subnets            = aws_subnet.public[*].id
  tags               = { Name = local.name }
}

# Envoy 宛てのターゲットグループ。Fargate(awsvpc) なので ip ターゲット。
resource "aws_lb_target_group" "envoy" {
  name        = "${local.name}-envoy"
  port        = 10000
  protocol    = "HTTP"
  target_type = "ip"
  vpc_id      = aws_vpc.this.id

  # Envoy の ingress listener(10000) に対するヘルスチェック。
  # 認証なしの口がないので、まずは "/" への応答（401 でも「生きている」とみなす）で見る。
  # TODO: Envoy admin(9901) の /ready を別ポートで見るほうが素直。必要なら health_check.port を 9901 に。
  health_check {
    path                = "/"
    port                = "traffic-port"
    matcher             = "200-499"
    interval            = 30
    timeout             = 5
    healthy_threshold   = 2
    unhealthy_threshold = 3
  }

  tags = { Name = "${local.name}-envoy" }
}

# HTTPS:443 → Envoy ターゲットグループ
resource "aws_lb_listener" "https" {
  load_balancer_arn = aws_lb.this.arn
  port              = 443
  protocol          = "HTTPS"
  ssl_policy        = "ELBSecurityPolicy-TLS13-1-2-2021-06"
  certificate_arn   = aws_acm_certificate_validation.this.certificate_arn

  default_action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.envoy.arn
  }
}

# HTTP:80 → 443 へリダイレクト（任意だが素直に付ける）
resource "aws_lb_listener" "http_redirect" {
  load_balancer_arn = aws_lb.this.arn
  port              = 80
  protocol          = "HTTP"

  default_action {
    type = "redirect"
    redirect {
      port        = "443"
      protocol    = "HTTPS"
      status_code = "HTTP_301"
    }
  }
}
