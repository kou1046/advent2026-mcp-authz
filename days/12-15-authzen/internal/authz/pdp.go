// Package authz は、MCP サーバー（PEP）が認可判断を外の PDP に問い合わせるための
// 抽象（PDP interface）と、問い合わせに使う型を定義する。
//
// 実装は AuthZEN Authorization API over HTTP（httppdp）。向き先（discovery の
// /.well-known/authzen-configuration）を変えれば、自作 Go PDP ↔ Keycloak を
// 差し替えられる。PEP は interface にだけ依存するので、差し替えても middleware も
// ハンドラも無改修（＝標準化の旨み）。
package authz

import "context"

// Subject は「誰が」。capability 判定では Properties に roles を載せる。
type Subject struct {
	Type       string
	ID         string
	Properties map[string]any // 例: {"roles": [...]}
}

// Action は「何を」。ツールの操作に対応（can_read / can_write / ...）。
type Action struct {
	Name ActionName
}

// Resource は「何に」。AuthZEN では type と id が必須なので送るが、
// capability ポリシーは判断に使わない（owner 等の素性を見ない）。
type Resource struct {
	Type string
	ID   string
}

// Request は1件の評価の問い合わせ。AuthZEN の evaluation に対応する。
type Request struct {
	Subject  Subject
	Action   Action
	Resource Resource
	Context  map[string]any // 任意（時刻など）
}

// Decision は PDP の判断結果。
type Decision struct {
	Allow   bool
	Context map[string]any // 理由など（任意・ログ用）
}

// PDP は認可判断を外に問い合わせる口。
//
// 実装は AuthZEN over HTTP。テストではモックに差し替えられる。
type PDP interface {
	// Evaluate は1件の認可を問い合わせる。
	//   - 拒否は Decision{Allow:false}（error ではない）。
	//   - error は「PDP に届かない／壊れている」など、判断そのものが得られなかったとき。
	Evaluate(ctx context.Context, req Request) (Decision, error)
}

// Allow は fail-closed のショートカット。
// PDP に届かない等で error が出たら、安全側に倒して false（拒否）にする。
// middleware はこれを使う。「許可が取れた」ときだけ true。
func Allow(ctx context.Context, p PDP, req Request) bool {
	d, err := p.Evaluate(ctx, req)
	return err == nil && d.Allow
}

// UserSubject は、検証済みトークンの sub / roles から Subject を組む補助。
// トークンの []string は AsRoles で型付きにしてから渡す。
func UserSubject(sub string, roles []Role) Subject {
	return Subject{
		Type: "user",
		ID:   sub,
		Properties: map[string]any{
			"roles": toStrings(roles),
		},
	}
}
