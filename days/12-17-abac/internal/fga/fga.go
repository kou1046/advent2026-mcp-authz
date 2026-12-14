// Package fga は OpenFGA（ReBAC サーバー）への薄いラッパー。
//
// 役割は2つに分かれる。
//   - 判定（PDP が使う）：Check（点）/ ListObjects（一覧）。関係だけで答える。
//   - タプル管理（アプリ＝PEP が使う）：Write。作成・共有のときに関係を書く。
//
// store と authorization model は MCP が起動時に EnsureStore で用意し、PDP は Resolve で
// その store 名を引き当てる（fga CLI は要らない）。memory datastore なので
// OpenFGA を作り直すと中身は消える。
package fga

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"time"

	openfga "github.com/openfga/go-sdk"
	"github.com/openfga/go-sdk/client"
	"github.com/openfga/language/pkg/go/transformer"
)

// StoreName は MCP と PDP が待ち合わせに使う store 名。
const StoreName = "notes"

// GrantCondition は model.fga に書いた時間制限の条件名。期限つき共有のタプルに添える。
const GrantCondition = "non_expired_grant"

// 関係の宣言（authorization model）。記事と同じ DSL を model.fga に置き、起動時に JSON へ変換する。
// ソースは DSL（人が読める）、OpenFGA へ渡すのは JSON、という実プロジェクトと同じ形。
//
//go:embed model.fga
var modelDSL string

// Client は OpenFGA の HTTP API に向いたクライアント。store/model は EnsureStore か Resolve で確定する。
type Client struct {
	c *client.OpenFgaClient
}

// New は OpenFGA の HTTP API（例: http://openfga:8080）に向くクライアントを作る。
func New(apiURL string) (*Client, error) {
	c, err := client.NewSdkClient(&client.ClientConfiguration{ApiUrl: apiURL})
	if err != nil {
		return nil, err
	}
	return &Client{c: c}, nil
}

// EnsureStore は store "notes" と authorization model を用意する（MCP が起動時に1回）。
// 既にあれば作り直さず、最新の model を使う。
func (f *Client) EnsureStore(ctx context.Context) error {
	id, err := f.findStore(ctx)
	if err != nil {
		return err
	}
	if id == "" {
		res, err := f.c.CreateStore(ctx).Body(client.ClientCreateStoreRequest{Name: StoreName}).Execute()
		if err != nil {
			return fmt.Errorf("create store: %w", err)
		}
		id = res.GetId()
	}
	if err := f.c.SetStoreId(id); err != nil {
		return err
	}

	// すでに model があればそれを使う。無ければ宣言を書く。
	if modelID, err := f.latestModel(ctx); err != nil {
		return err
	} else if modelID != "" {
		return f.c.SetAuthorizationModelId(modelID)
	}

	modelJSON, err := transformer.TransformDSLToJSON(modelDSL)
	if err != nil {
		return fmt.Errorf("transform model DSL: %w", err)
	}
	var body client.ClientWriteAuthorizationModelRequest
	if err := json.Unmarshal([]byte(modelJSON), &body); err != nil {
		return fmt.Errorf("parse model: %w", err)
	}
	res, err := f.c.WriteAuthorizationModel(ctx).Body(body).Execute()
	if err != nil {
		return fmt.Errorf("write model: %w", err)
	}
	return f.c.SetAuthorizationModelId(res.GetAuthorizationModelId())
}

// Resolve は既にある store "notes" と最新 model を引き当てる（PDP が使う）。
// まだ無ければ error（MCP が作る前。呼び元はリトライする）。
func (f *Client) Resolve(ctx context.Context) error {
	id, err := f.findStore(ctx)
	if err != nil {
		return err
	}
	if id == "" {
		return fmt.Errorf("store %q not found yet", StoreName)
	}
	if err := f.c.SetStoreId(id); err != nil {
		return err
	}
	modelID, err := f.latestModel(ctx)
	if err != nil {
		return err
	}
	if modelID == "" {
		return fmt.Errorf("no authorization model yet")
	}
	return f.c.SetAuthorizationModelId(modelID)
}

func (f *Client) findStore(ctx context.Context) (string, error) {
	res, err := f.c.ListStores(ctx).Execute()
	if err != nil {
		return "", fmt.Errorf("list stores: %w", err)
	}
	for _, s := range res.GetStores() {
		if s.GetName() == StoreName {
			return s.GetId(), nil
		}
	}
	return "", nil
}

// latestModel は store にある最新の model id（無ければ空）。ReadAuthorizationModels は新しい順。
func (f *Client) latestModel(ctx context.Context) (string, error) {
	res, err := f.c.ReadAuthorizationModels(ctx).Execute()
	if err != nil {
		return "", fmt.Errorf("read models: %w", err)
	}
	ms := res.GetAuthorizationModels()
	if len(ms) == 0 {
		return "", nil
	}
	return ms[0].GetId(), nil
}

// Check は user が object に relation を持つか（AuthZEN Evaluation の中身）。
// now は「いまの値」。期限つき共有（condition）の判定に使うため、判定の瞬間の時刻を OpenFGA に渡す。
func (f *Client) Check(ctx context.Context, user, relation, object string, now time.Time) (bool, error) {
	nowCtx := nowContext(now)
	res, err := f.c.Check(ctx).Body(client.ClientCheckRequest{
		User: user, Relation: relation, Object: object, Context: &nowCtx,
	}).Execute()
	if err != nil {
		return false, err
	}
	return res.GetAllowed(), nil
}

// ListObjects は user が relation を持つ objectType の一覧（AuthZEN Resource Search の中身）。
// 返りは "note:1" 形式。now は Check と同じく、期限切れを一覧からも外すために判定時の時刻を渡す。
func (f *Client) ListObjects(ctx context.Context, user, relation, objectType string, now time.Time) ([]string, error) {
	nowCtx := nowContext(now)
	res, err := f.c.ListObjects(ctx).Body(client.ClientListObjectsRequest{
		User: user, Relation: relation, Type: objectType, Context: &nowCtx,
	}).Execute()
	if err != nil {
		return nil, err
	}
	return res.GetObjects(), nil
}

// nowContext は condition に渡す「いまの値」。current_time だけ。
// 呼び手に時刻を言わせず、判定側（PDP）が持つ now を入れる。
func nowContext(now time.Time) map[string]interface{} {
	return map[string]interface{}{"current_time": now.UTC().Format(time.RFC3339)}
}

// Write はタプルを1つ書く（owner / editor / viewer）。アプリ（PEP）が作成・共有で呼ぶ。
func (f *Client) Write(ctx context.Context, user, relation, object string) error {
	_, err := f.c.Write(ctx).Body(client.ClientWriteRequest{
		Writes: []client.ClientTupleKey{{User: user, Relation: relation, Object: object}},
	}).Execute()
	return err
}

// WriteGrant は期限つきのタプルを書く（時間制限つき共有）。
// 関係（viewer）はそのまま、condition non_expired_grant を添える。
// grant_time（共有した時刻）と grant_duration（有効期間）はタプルに保存される固定値。
// 判定のとき渡す current_time と合わせて、current_time < grant_time + grant_duration なら通る。
func (f *Client) WriteGrant(ctx context.Context, user, relation, object string, grantTime time.Time, duration time.Duration) error {
	cond := openfga.RelationshipCondition{
		Name: GrantCondition,
		Context: &map[string]interface{}{
			"grant_time":     grantTime.UTC().Format(time.RFC3339),
			"grant_duration": fmt.Sprintf("%ds", int64(duration.Seconds())),
		},
	}
	_, err := f.c.Write(ctx).Body(client.ClientWriteRequest{
		Writes: []client.ClientTupleKey{{User: user, Relation: relation, Object: object, Condition: &cond}},
	}).Execute()
	return err
}

// Delete は user・relation・object が一致するタプルを消す。無ければ何もしない。
// 期限つき共有の作り直しに使う：期限切れでもタプルは OpenFGA に残るので、同じ相手にもう一度貸すには、
// 残った古いタプルを先に消す（OpenFGA は同じ (user, relation, object) を二度書けない）。
func (f *Client) Delete(ctx context.Context, user, relation, object string) error {
	u, rel := user, relation
	res, err := f.c.Read(ctx).Body(client.ClientReadRequest{User: &u, Relation: &rel, Object: &object}).Execute()
	if err != nil {
		return fmt.Errorf("read tuple: %w", err)
	}
	if len(res.GetTuples()) == 0 {
		return nil
	}
	_, err = f.c.Write(ctx).Body(client.ClientWriteRequest{
		Deletes: []client.ClientTupleKeyWithoutCondition{{User: user, Relation: relation, Object: object}},
	}).Execute()
	return err
}

// DeleteObject は object（例: note:n1）に紐づくタプルを全部消す。
// メモを消すときに呼ぶ。残すと、一覧の逆引き（ListObjects）が幽霊 id を返し続ける。
func (f *Client) DeleteObject(ctx context.Context, object string) error {
	res, err := f.c.Read(ctx).Body(client.ClientReadRequest{Object: &object}).Execute()
	if err != nil {
		return fmt.Errorf("read tuples: %w", err)
	}
	tuples := res.GetTuples()
	if len(tuples) == 0 {
		return nil
	}
	deletes := make([]client.ClientTupleKeyWithoutCondition, 0, len(tuples))
	for _, t := range tuples {
		k := t.GetKey()
		deletes = append(deletes, client.ClientTupleKeyWithoutCondition{
			User: k.GetUser(), Relation: k.GetRelation(), Object: k.GetObject(),
		})
	}
	if _, err := f.c.Write(ctx).Body(client.ClientWriteRequest{Deletes: deletes}).Execute(); err != nil {
		return fmt.Errorf("delete tuples: %w", err)
	}
	return nil
}
