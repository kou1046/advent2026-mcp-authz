package authz

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"

	"github.com/kou1046/advent2026-mcp-authz/days/12-18-peel-authz-to-envoy/internal/authzen"
)

// httpPDP は AuthZEN over HTTP で PDP に問い合わせる PDP 実装。
// 口は2つ：evaluation（点チェック）と search/resource（一覧）。どちらも discovery で場所を知る。
type httpPDP struct {
	discoveryURL string
	bearer       string
	http         *http.Client

	mu        sync.Mutex
	evalURL   string // discovery で確定した評価エンドポイント
	searchURL string // discovery で確定した検索エンドポイント
}

var _ PDP = (*httpPDP)(nil)

// NewHTTPPDP は向き先（discovery URL）だけ受け取る。実際の discovery は初回利用のとき。
func NewHTTPPDP(discoveryURL, bearer string) *httpPDP {
	return &httpPDP{discoveryURL: discoveryURL, bearer: bearer, http: http.DefaultClient}
}

// resolve は discovery で評価・検索エンドポイントを確定する（成功するまで毎回試す）。
func (c *httpPDP) resolve(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.evalURL != "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.discoveryURL, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("pdp discovery: %w", err)
	}
	defer resp.Body.Close()
	var cfg authzen.AuthzenConfiguration
	if err := json.NewDecoder(resp.Body).Decode(&cfg); err != nil {
		return fmt.Errorf("pdp discovery decode: %w", err)
	}
	if cfg.AccessEvaluationEndpoint == "" {
		return fmt.Errorf("pdp discovery: access_evaluation_endpoint が空")
	}
	c.evalURL = cfg.AccessEvaluationEndpoint
	if cfg.ResourceSearchEndpoint != nil {
		c.searchURL = *cfg.ResourceSearchEndpoint
	}
	return nil
}

// Evaluate は authz.Request を AuthZEN の evaluation に変換して POST し、Decision を返す。
func (c *httpPDP) Evaluate(ctx context.Context, r Request) (Decision, error) {
	if err := c.resolve(ctx); err != nil {
		return Decision{}, err
	}

	body := authzen.AccessEvaluationRequest{
		Subject:  authzen.Subject{Type: r.Subject.Type, Id: r.Subject.ID, Properties: toProps(r.Subject.Properties)},
		Action:   authzen.Action{Name: string(r.Action.Name)},
		Resource: authzen.Resource{Type: r.Resource.Type, Id: r.Resource.ID},
	}
	var dec authzen.Decision
	if err := c.post(ctx, c.evalURL, body, &dec); err != nil {
		return Decision{}, fmt.Errorf("pdp evaluate: %w", err)
	}

	log.Printf("pep->pdp evaluation user=%s action=%s resource=%s:%s",
		r.Subject.ID, r.Action.Name, r.Resource.Type, r.Resource.ID)
	log.Printf("pep<-pdp decision=%t", dec.Decision)

	out := Decision{Allow: dec.Decision}
	if dec.Context != nil {
		out.Context = *dec.Context
	}
	return out, nil
}

// Search は authz.SearchRequest を AuthZEN の resource search に変換して POST し、resource id 一覧を返す。
func (c *httpPDP) Search(ctx context.Context, r SearchRequest) ([]string, error) {
	if err := c.resolve(ctx); err != nil {
		return nil, err
	}
	if c.searchURL == "" {
		return nil, fmt.Errorf("pdp search: この PDP は resource search に対応していない")
	}

	body := authzen.ResourceSearchRequest{
		Subject:  authzen.Subject{Type: r.Subject.Type, Id: r.Subject.ID},
		Action:   authzen.Action{Name: string(r.Action.Name)},
		Resource: authzen.ResourceQuery{Type: r.ResourceType},
	}
	var out authzen.ResourceSearchResponse
	if err := c.post(ctx, c.searchURL, body, &out); err != nil {
		return nil, fmt.Errorf("pdp search: %w", err)
	}

	ids := make([]string, 0, len(out.Results))
	for _, res := range out.Results {
		ids = append(ids, res.Id)
	}

	log.Printf("pep->pdp search user=%s action=%s type=%s", r.Subject.ID, r.Action.Name, r.ResourceType)
	log.Printf("pep<-pdp resources=%v", ids)
	return ids, nil
}

// post は body を JSON で POST し、200 のときだけ out にデコードする。200 以外は error（呼び元で fail-closed）。
func (c *httpPDP) post(ctx context.Context, url string, body, out any) error {
	buf, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(buf))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func toProps(m map[string]any) *map[string]interface{} {
	if m == nil {
		return nil
	}
	return &m
}
