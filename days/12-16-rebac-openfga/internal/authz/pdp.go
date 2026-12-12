// Package authz は、MCP サーバー（PEP）が認可判断を外の PDP に問い合わせるための
// 抽象（PDP interface）と、問い合わせに使う型を定義する。
//
// 実装は AuthZEN Authorization API over HTTP（httppdp）。今日は口が2つ：
//   - Evaluate（点チェック）＝ AuthZEN Access Evaluation
//   - Search（一覧）        ＝ AuthZEN Resource Search
//
// PEP は interface にだけ依存するので、PDP の中身（今回は OpenFGA proxy）を差し替えても無改修。
package authz

import "context"

// Subject は「誰が」。今日は ID をそのまま OpenFGA の user（user:alice）に使う。role は持たない。
type Subject struct {
	Type       string
	ID         string
	Properties map[string]any
}

// Action は「何を」。ツールの操作に対応（can_read / can_write / can_delete / can_share）。
type Action struct {
	Name ActionName
}

// Resource は「何に」。type と id が OpenFGA の object（note:1）になる。
type Resource struct {
	Type string
	ID   string
}

// Request は1件の評価の問い合わせ（AuthZEN の evaluation）。
type Request struct {
	Subject  Subject
	Action   Action
	Resource Resource
	Context  map[string]any
}

// Decision は PDP の判断結果。
type Decision struct {
	Allow   bool
	Context map[string]any
}

// SearchRequest は一覧の問い合わせ（AuthZEN の resource search）。
// 「この subject が、この action をできる ResourceType はどれ？」。resource の id は指定しない。
type SearchRequest struct {
	Subject      Subject
	Action       Action
	ResourceType string
}

// PDP は認可判断を外に問い合わせる口。
type PDP interface {
	// Evaluate は1件の認可を問い合わせる。拒否は Decision{Allow:false}、error は判断が得られなかったとき。
	Evaluate(ctx context.Context, req Request) (Decision, error)
	// Search は、subject が action できる resource の id 一覧を返す（例: ["n1","n3"]）。
	Search(ctx context.Context, req SearchRequest) ([]string, error)
}

// Allow は fail-closed のショートカット。error が出たら安全側に倒して false（拒否）。
func Allow(ctx context.Context, p PDP, req Request) bool {
	d, err := p.Evaluate(ctx, req)
	return err == nil && d.Allow
}

// UserSubject は、検証済みトークンのユーザー名から Subject を組む補助。
func UserSubject(username string) Subject {
	return Subject{Type: "user", ID: username}
}
