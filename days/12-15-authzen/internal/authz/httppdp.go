package authz

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"

	"github.com/kou1046/advent2026-mcp-authz/days/12-15-authzen/internal/authzen"
)

// httpPDP は AuthZEN over HTTP で PDP に問い合わせる PDP 実装。
// 自作 Go PDP でも Keycloak でも、discovery の向き先を変えるだけで差し替えられる（PEP は無改修）。
//
// NOTE: POST 先は discovery で得た access_evaluation_endpoint（絶対 URL）に直接送る。
// 生成 client のメソッドは spec のパス（/access/v1/evaluation）を固定で埋め込むため、
// パスの違う Keycloak（/realms/.../authzen/...）には使えない。型（models）だけ生成物を使う。
type httpPDP struct {
	discoveryURL string
	bearer       string
	http         *http.Client

	mu      sync.Mutex
	evalURL string // discovery で確定した評価エンドポイント（遅延解決）
}

var _ PDP = (*httpPDP)(nil)

// NewHTTPPDP は向き先（discovery URL）だけ受け取る。実際の discovery は初回評価のとき。
// swap はこの discoveryURL を変えるだけ。
func NewHTTPPDP(discoveryURL, bearer string) *httpPDP {
	return &httpPDP{discoveryURL: discoveryURL, bearer: bearer, http: http.DefaultClient}
}

// resolve は discovery で評価エンドポイントを確定する。成功するまで毎回試す（起動順レース対策）。
func (c *httpPDP) resolve(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.evalURL != "" {
		return c.evalURL, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.discoveryURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("pdp discovery: %w", err)
	}
	defer resp.Body.Close()
	var cfg authzen.AuthzenConfiguration
	if err := json.NewDecoder(resp.Body).Decode(&cfg); err != nil {
		return "", fmt.Errorf("pdp discovery decode: %w", err)
	}
	if cfg.AccessEvaluationEndpoint == "" {
		return "", fmt.Errorf("pdp discovery: access_evaluation_endpoint が空")
	}
	c.evalURL = cfg.AccessEvaluationEndpoint
	return c.evalURL, nil
}

// Evaluate は authz.Request を AuthZEN の evaluation に変換して POST し、Decision を返す。
func (c *httpPDP) Evaluate(ctx context.Context, r Request) (Decision, error) {
	evalURL, err := c.resolve(ctx)
	if err != nil {
		return Decision{}, err
	}

	body := authzen.AccessEvaluationRequest{
		Subject:  authzen.Subject{Type: r.Subject.Type, Id: r.Subject.ID, Properties: toProps(r.Subject.Properties)},
		Action:   authzen.Action{Name: string(r.Action.Name)},
		Resource: authzen.Resource{Type: r.Resource.Type, Id: r.Resource.ID},
	}
	buf, err := json.Marshal(body)
	if err != nil {
		return Decision{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, evalURL, bytes.NewReader(buf))
	if err != nil {
		return Decision{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return Decision{}, fmt.Errorf("pdp evaluate: %w", err)
	}
	defer resp.Body.Close()

	// 拒否は 200 + {"decision": false}。200 以外は「判断が得られなかった」＝error（呼び元で fail-closed）。
	if resp.StatusCode != http.StatusOK {
		return Decision{}, fmt.Errorf("pdp evaluate: status %d", resp.StatusCode)
	}

	var dec authzen.Decision
	if err := json.NewDecoder(resp.Body).Decode(&dec); err != nil {
		return Decision{}, fmt.Errorf("pdp evaluate decode: %w", err)
	}

	// PEP が PDP に何を送って、何を受け取ったか。request body そのままと decision。
	log.Printf("pep->pdp POST %s req=%s", evalURL, buf)
	log.Printf("pep<-pdp decision=%t", dec.Decision)

	out := Decision{Allow: dec.Decision}
	if dec.Context != nil {
		out.Context = *dec.Context
	}
	return out, nil
}

// toProps は map を生成モデルの *map に変換する（nil は nil のまま）。
func toProps(m map[string]any) *map[string]interface{} {
	if m == nil {
		return nil
	}
	return &m
}
