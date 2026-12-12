package authz

// 文字列直書きのタイポを防ぐための「名前」の型。
// ワイヤ（AuthZEN JSON）では文字列になるが、Go コード内はこの型で扱う。

// ToolName は MCP のツール名。
type ToolName string

const (
	ToolReadNote   ToolName = "read_note"
	ToolWriteNote  ToolName = "write_note"
	ToolDeleteNote ToolName = "delete_note"
	ToolShareNote  ToolName = "share_note"
)

// ActionName は AuthZEN の action.name。PDP の裏で OpenFGA の relation に対応づく
// （can_read→viewer / can_write→editor / can_delete→owner / can_share→owner）。
type ActionName string

const (
	CanRead   ActionName = "can_read"
	CanWrite  ActionName = "can_write"
	CanDelete ActionName = "can_delete"
	CanShare  ActionName = "can_share"
)
