package authz

import (
	"context"
	"errors"
)

// ErrForbidden は、PDP が拒否した（または判断が取れなかった）ときに返す。
var ErrForbidden = errors.New("authz: forbidden")

// Guard は「ツール名 → action」を知っていて、PDP に強制を効かせる PEP の要。
type Guard struct {
	pdp       PDP
	actionFor map[ToolName]ActionName // tool 名 → AuthZEN の action
}

// NewGuard は、PDP と「ツール名→action」の対応表から Guard を作る。
// 対応表＝「どのツールに何の関係が要るか」の宣言。ここに無いツールは拒否（fail-closed）。
func NewGuard(pdp PDP, actionFor map[ToolName]ActionName) *Guard {
	return &Guard{pdp: pdp, actionFor: actionFor}
}

// Check は、ツール実行の直前に1回呼ぶ点チェック。許可されなければ ErrForbidden。
// resourceID は対象のメモ id（PDP の裏で note:<id> になる）。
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

// Search は、subject が tool の action をできる resource id の一覧を返す（一覧ツール用）。
// PDP に届かない等で取れなければ error（呼び元で fail-closed）。
func (g *Guard) Search(ctx context.Context, tool ToolName, resourceType string) ([]string, error) {
	action, ok := g.actionFor[tool]
	if !ok {
		return nil, ErrForbidden
	}
	sub, ok := SubjectFromContext(ctx)
	if !ok {
		return nil, ErrForbidden
	}
	return g.pdp.Search(ctx, SearchRequest{
		Subject:      sub,
		Action:       Action{Name: action},
		ResourceType: resourceType,
	})
}

// --- subject を context で受け渡す（検証済みトークン → middleware） ---

type subjectKey struct{}

// WithSubject は、トークン検証層が subject を context に積むのに使う。
func WithSubject(ctx context.Context, s Subject) context.Context {
	return context.WithValue(ctx, subjectKey{}, s)
}

// SubjectFromContext は、積まれた subject を取り出す。
func SubjectFromContext(ctx context.Context) (Subject, bool) {
	s, ok := ctx.Value(subjectKey{}).(Subject)
	return s, ok
}
