# イメージの置き場。自作 Go 3本（adapter / aggregator / mcp）＋ 設定を焼いた 2本（envoy / collector）。
#   envoy / collector はベースイメージに設定（envoy.yaml.tmpl / collector config）を焼いてローカルで
#   ビルドし、ここに push する。どれも var.image_tag のタグで ECS が引く。

locals {
  ecr_repos = ["adapter", "aggregator", "mcp", "envoy", "collector"]
}

resource "aws_ecr_repository" "this" {
  for_each             = toset(local.ecr_repos)
  name                 = "${local.name}/${each.key}" # 例：advent-mcp-gw/adapter
  image_tag_mutability = "MUTABLE"

  # 検証用。make destroy のとき、push 済みイメージが残っていてもリポジトリごと消せるように。
  # これが無いと RepositoryNotEmptyException で destroy が止まる。
  force_delete = true

  image_scanning_configuration {
    scan_on_push = true
  }

  tags = { Name = "${local.name}-${each.key}" }
}
