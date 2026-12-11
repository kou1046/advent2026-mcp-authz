package authz

import (
	"context"
	"encoding/json"
	"errors"
)

// ErrForbidden は、PDP が拒否した（または判断が取れなかった）ときに返す。
// MCP（PEP）はこれを受けて、ツールを実行せずユーザーに拒否を返す。
var ErrForbidden = errors.New("authz: forbidden")

// ToolCall は tools/call の中身。dispatcher に渡る1件。
type ToolCall struct {
	Name string          // ツール名（read_note / write_note / ...）
	Args json.RawMessage // ツール引数（id などが入る）
}

// ToolHandler は tools/call を1件さばく。MCP の本来の dispatcher がこの形。
type ToolHandler func(ctx context.Context, call ToolCall) (any, error)

// Guard は「ツール名 → action」を知っていて、PDP に強制を効かせる PEP の要。
type Guard struct {
	pdp       PDP
	actionFor map[ToolName]ActionName // tool 名 → AuthZEN の action
}

// NewGuard は、PDP と「ツール名→action」の対応表から Guard を作る。
// 対応表＝「どのツールに何の権限が要るか」の宣言。ここに無いツールは拒否（fail-closed）。
func NewGuard(pdp PDP, actionFor map[ToolName]ActionName) *Guard {
	return &Guard{pdp: pdp, actionFor: actionFor}
}

// RequirePolicy は、ツール実行の前に PDP に聞く middleware。
// 本来の dispatcher（next）を包んで使う：
//
//	dispatch = guard.RequirePolicy(dispatch)
//
// 全ての tools/call がここを通るので、ツールを足しても強制を書き忘れようがない。
func (g *Guard) RequirePolicy(next ToolHandler) ToolHandler {
	return func(ctx context.Context, call ToolCall) (any, error) {
		if err := g.Check(ctx, ToolName(call.Name), resourceID(call.Args)); err != nil {
			return nil, err
		}
		return next(ctx, call) // 許可されてから本処理（＝メモ取得など）。check-first。
	}
}

// Check は、ツール実行の直前に1回呼ぶ強制。許可されなければ ErrForbidden。
// switch で分岐する dispatcher（本ラボの MCP）はこれを callTool の頭で呼ぶ。
func (g *Guard) Check(ctx context.Context, tool ToolName, resourceID string) error {
	action, ok := g.actionFor[tool]
	if !ok {
		return ErrForbidden // 対応表に無いツールは通さない（fail-closed）
	}
	sub, ok := SubjectFromContext(ctx)
	if !ok {
		return ErrForbidden // 検証済みトークン（subject）が無ければ通さない
	}
	req := Request{
		Subject:  sub,
		Action:   Action{Name: action},
		Resource: Resource{Type: "note", ID: resourceID},
	}
	if !Allow(ctx, g.pdp, req) { // ← PDP に聞く。取れたときだけ true（fail-closed）
		return ErrForbidden
	}
	return nil
}

// --- subject を context で受け渡す（検証済みトークン → middleware） ---

type subjectKey struct{}

// WithSubject は、トークン検証層が subject（role 入り）を context に積むのに使う。
func WithSubject(ctx context.Context, s Subject) context.Context {
	return context.WithValue(ctx, subjectKey{}, s)
}

// SubjectFromContext は、積まれた subject を取り出す。
func SubjectFromContext(ctx context.Context) (Subject, bool) {
	s, ok := ctx.Value(subjectKey{}).(Subject)
	return s, ok
}

// resourceID は引数から id を best-effort で取る（無ければ空）。
// capability ポリシーは resource を見ないので、空でも判断は変わらない。
func resourceID(args json.RawMessage) string {
	var a struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(args, &a)
	return a.ID
}
