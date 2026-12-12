// Package fga は OpenFGA（ReBAC サーバー）への薄いラッパー。
//
// 役割は2つに分かれる。
//   - 判定（PDP が使う）：Check（点）/ ListObjects（一覧）。関係だけで答える。
//   - タプル管理（アプリ＝PEP が使う）：Write。作成・共有のときに関係を書く。
//
// store と authorization model は MCP が起動時に EnsureStore で用意し、PDP は Resolve で
// その store 名を引き当てる（.fga ファイルや fga CLI は要らない）。memory datastore なので
// OpenFGA を作り直すと中身は消える。
package fga

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/openfga/go-sdk/client"
)

// StoreName は MCP と PDP が待ち合わせに使う store 名。
const StoreName = "notes"

// 関係の宣言（authorization model）。記事の DSL と同じ内容を JSON にしたもの。
//
//	type note
//	  relations
//	    define owner:  [user]
//	    define editor: [user] or owner
//	    define viewer: [user, team#member] or editor
const modelJSON = `{
  "schema_version": "1.1",
  "type_definitions": [
    { "type": "user" },
    {
      "type": "team",
      "relations": { "member": { "this": {} } },
      "metadata": { "relations": { "member": { "directly_related_user_types": [ { "type": "user" } ] } } }
    },
    {
      "type": "note",
      "relations": {
        "owner":  { "this": {} },
        "editor": { "union": { "child": [ { "this": {} }, { "computedUserset": { "relation": "owner" } } ] } },
        "viewer": { "union": { "child": [ { "this": {} }, { "computedUserset": { "relation": "editor" } } ] } }
      },
      "metadata": { "relations": {
        "owner":  { "directly_related_user_types": [ { "type": "user" } ] },
        "editor": { "directly_related_user_types": [ { "type": "user" } ] },
        "viewer": { "directly_related_user_types": [ { "type": "user" }, { "type": "team", "relation": "member" } ] }
      } }
    }
  ]
}`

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
func (f *Client) Check(ctx context.Context, user, relation, object string) (bool, error) {
	res, err := f.c.Check(ctx).Body(client.ClientCheckRequest{
		User: user, Relation: relation, Object: object,
	}).Execute()
	if err != nil {
		return false, err
	}
	return res.GetAllowed(), nil
}

// ListObjects は user が relation を持つ objectType の一覧（AuthZEN Resource Search の中身）。
// 返りは "note:1" 形式。
func (f *Client) ListObjects(ctx context.Context, user, relation, objectType string) ([]string, error) {
	res, err := f.c.ListObjects(ctx).Body(client.ClientListObjectsRequest{
		User: user, Relation: relation, Type: objectType,
	}).Execute()
	if err != nil {
		return nil, err
	}
	return res.GetObjects(), nil
}

// Write はタプルを1つ書く（owner / editor / viewer）。アプリ（PEP）が作成・共有で呼ぶ。
func (f *Client) Write(ctx context.Context, user, relation, object string) error {
	_, err := f.c.Write(ctx).Body(client.ClientWriteRequest{
		Writes: []client.ClientTupleKey{{User: user, Relation: relation, Object: object}},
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
