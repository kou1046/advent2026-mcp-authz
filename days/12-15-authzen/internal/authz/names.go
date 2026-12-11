package authz

// 文字列直書きのタイポを防ぐための「名前」の型。
// ワイヤ（AuthZEN JSON）や policy.yaml では文字列になるが、Go コード内はこの型で扱う。

// ToolName は MCP のツール名。
type ToolName string

const (
	ToolReadNote   ToolName = "read_note"
	ToolWriteNote  ToolName = "write_note"
	ToolDeleteNote ToolName = "delete_note"
)

// ActionName は AuthZEN の action.name。
type ActionName string

const (
	CanRead   ActionName = "can_read"
	CanWrite  ActionName = "can_write"
	CanDelete ActionName = "can_delete"
)

// Role はロール。
type Role string

const (
	RoleReader Role = "reader"
	RoleWriter Role = "writer"
	RoleAdmin  Role = "admin"
)

// AsRoles は、トークンから来た []string を型付きに変換する補助。
func AsRoles(ss []string) []Role { return convert[Role](ss) }

func convert[T ~string](ss []string) []T {
	out := make([]T, len(ss))
	for i, s := range ss {
		out[i] = T(s)
	}
	return out
}

func toStrings[T ~string](xs []T) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = string(x)
	}
	return out
}
