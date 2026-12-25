# PDP。policy store（STRICT＋スキーマ）と、静的ポリシー2本。
#   アダプタが IsAuthorized を呼ぶ：
#     principal MCP::User::"<cognito:username>"、action MCP::Action::"CallTool"、resource MCP::Tool::"<接頭辞つき tool 名>"。
#   ポリシー：全員 permit、ただし bob の b__add_task だけ forbid。

resource "aws_verifiedpermissions_policy_store" "this" {
  validation_settings {
    mode = "STRICT"
  }
  description = "${local.name} MCP tool authorization"
}

# スキーマ（namespace MCP）：entity User / Tool、action CallTool（User → Tool）。
resource "aws_verifiedpermissions_schema" "this" {
  policy_store_id = aws_verifiedpermissions_policy_store.this.id

  definition {
    value = jsonencode({
      MCP = {
        entityTypes = {
          User = { shape = { type = "Record", attributes = {} } }
          Tool = { shape = { type = "Record", attributes = {} } }
        }
        actions = {
          CallTool = {
            appliesTo = {
              principalTypes = ["User"]
              resourceTypes  = ["Tool"]
            }
          }
        }
      }
    })
  }
}

# permit：全員 CallTool を許可。
resource "aws_verifiedpermissions_policy" "permit_all" {
  policy_store_id = aws_verifiedpermissions_policy_store.this.id

  definition {
    static {
      description = "全員 CallTool を許可"
      statement   = <<-CEDAR
        permit (
          principal,
          action == MCP::Action::"CallTool",
          resource
        );
      CEDAR
    }
  }

  depends_on = [aws_verifiedpermissions_schema.this]
}

# forbid：bob の b__add_task だけ不許可（permit より forbid が勝つ）。
resource "aws_verifiedpermissions_policy" "forbid_bob_add_task" {
  policy_store_id = aws_verifiedpermissions_policy_store.this.id

  definition {
    static {
      description = "bob は b__add_task を呼べない"
      statement   = <<-CEDAR
        forbid (
          principal == MCP::User::"bob",
          action == MCP::Action::"CallTool",
          resource == MCP::Tool::"b__add_task"
        );
      CEDAR
    }
  }

  depends_on = [aws_verifiedpermissions_schema.this]
}
