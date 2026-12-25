// Command adapter は、Envoy の ext_authz から呼ばれる最小の PDP アダプタ。
//
// Day 20 の自作 PDP を、AWS Verified Permissions（AVP）に置き換えたもの。
// Envoy が検証（jwt_authn）を済ませ、元リクエスト（MCP の JSON-RPC body）と
// ヘッダ x-mcp-user（cognito:username）をここ（POST /ext_authz）に転送する。
//
//   - body の method を見て、tools/call のときだけ params.name（接頭辞つき tool 名、
//     例 b__add_task）を取り出し、AVP の IsAuthorized に聞く。
//     principal MCP::User::"<x-mcp-user>" / action MCP::Action::"CallTool" /
//     resource MCP::Tool::"<tool 名>"。ALLOW→200、DENY→403。
//   - initialize / tools/list は判定せず 200（discovery は素通し）。
//   - x-mcp-user が無い・body が読めないときは 403（fail-closed）。
//
// OpenAPI（api/adapter.yaml）から生成した ServerInterface を実装する。
package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/verifiedpermissions"
	avptypes "github.com/aws/aws-sdk-go-v2/service/verifiedpermissions/types"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/kou1046/advent2026-mcp-authz/days/12-23-deploy-mcp-gateway/api"
	"github.com/kou1046/advent2026-mcp-authz/days/12-23-deploy-mcp-gateway/internal/obs"
)

const maxBody = 1 << 20

// Cedar のスキーマに合わせた固定の型・アクション名。
const (
	principalType = "MCP::User"
	resourceType  = "MCP::Tool"
	actionType    = "MCP::Action"
	actionID      = "CallTool"
)

type adapter struct {
	avp           *verifiedpermissions.Client
	policyStoreID string
	logger        *slog.Logger
}

func main() {
	ctx := context.Background()
	addr := env("ADDR", ":9200")
	policyStoreID := os.Getenv("AVP_POLICY_STORE_ID")
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	// OTel（OTLP/HTTP → コレクター）を立てる。失敗しても起動は続ける（trace だけ無効）。
	shutdown, err := obs.Setup(ctx, env("OTEL_SERVICE_NAME", "adapter"))
	if err != nil {
		logger.Warn("otel setup failed; continuing without traces", "err", err)
	} else {
		defer func() { _ = shutdown(context.Background()) }()
	}

	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		logger.Error("cannot load AWS config", "err", err)
		os.Exit(1)
	}

	a := &adapter{
		avp:           verifiedpermissions.NewFromConfig(cfg),
		policyStoreID: policyStoreID,
		logger:        logger,
	}

	// 生成済みの Handler（OpenAPI のルーティング）に自分を差す。
	handler := api.HandlerFromMux(a, http.NewServeMux())
	logger.Info("adapter listening", "addr", addr, "policyStore", policyStoreID)
	if err := http.ListenAndServe(addr, handler); err != nil {
		logger.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

// --- ServerInterface の実装 ---

// ExtAuthz は POST /ext_authz。Envoy の ext_authz 本体。
func (a *adapter) ExtAuthz(w http.ResponseWriter, r *http.Request, params api.ExtAuthzParams) {
	a.decide(w, r, params.XMcpUser)
}

// ExtAuthzRest は POST /ext_authz/<元パス>。中身は ExtAuthz と同じ。
func (a *adapter) ExtAuthzRest(w http.ResponseWriter, r *http.Request, _ string, params api.ExtAuthzRestParams) {
	a.decide(w, r, params.XMcpUser)
}

// Healthz は GET /healthz。
func (a *adapter) Healthz(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

// decide は、転送された JSON-RPC body と x-mcp-user から allow/deny を決める。
func (a *adapter) decide(w http.ResponseWriter, r *http.Request, mcpUser *string) {
	// 利用者が無ければ、誰として聞けばいいか分からない。fail-closed で弾く。
	if mcpUser == nil || *mcpUser == "" {
		a.deny(w, "missing x-mcp-user")
		return
	}
	user := *mcpUser

	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
	if err != nil {
		a.deny(w, "cannot read body")
		return
	}

	var req api.JsonRpcRequest
	if len(body) > 0 {
		if json.Unmarshal(body, &req) != nil {
			// body が読めない＝tool 名が分からない。fail-closed。
			a.deny(w, "cannot parse body")
			return
		}
	}

	method := ""
	if req.Method != nil {
		method = *req.Method
	}

	// tools/call 以外（initialize / tools/list など discovery）は判定せず通す。
	if method != "tools/call" {
		a.allow(w, user, method, "")
		return
	}

	tool := ""
	if req.Params != nil && req.Params.Name != nil {
		tool = *req.Params.Name
	}
	if tool == "" {
		a.deny(w, "tools/call without params.name")
		return
	}

	// Envoy が付けた traceparent を継ぐ。これで PDP への問い合わせが 1 本のトレースに乗る。
	allowed, decision, err := a.isAuthorized(obs.Extract(r), user, tool)
	if err != nil {
		// AVP に聞けなかったら fail-closed。
		a.logger.Error("IsAuthorized error", "user", user, "tool", tool, "err", err)
		a.deny(w, "authorization backend error")
		return
	}
	if !allowed {
		a.logger.Info("deny", "user", user, "tool", tool, "decision", decision)
		a.deny(w, "denied by policy: "+decision)
		return
	}
	a.allow(w, user, method, tool)
}

// isAuthorized は、AVP に CallTool の可否を聞く。span "IsAuthorized" を張る
// （attr は user/tool/decision のみ。トークンは絶対に載せない）。
func (a *adapter) isAuthorized(ctx context.Context, user, tool string) (bool, string, error) {
	ctx, span := obs.Tracer().Start(ctx, "IsAuthorized")
	defer span.End()
	span.SetAttributes(
		attribute.String("mcp.user", user),
		attribute.String("mcp.tool", tool),
	)

	out, err := a.avp.IsAuthorized(ctx, &verifiedpermissions.IsAuthorizedInput{
		PolicyStoreId: &a.policyStoreID,
		Principal:     &avptypes.EntityIdentifier{EntityType: str(principalType), EntityId: str(user)},
		Action:        &avptypes.ActionIdentifier{ActionType: str(actionType), ActionId: str(actionID)},
		Resource:      &avptypes.EntityIdentifier{EntityType: str(resourceType), EntityId: str(tool)},
		// entities は使わない（属性未使用なので空でよい）。
	})
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return false, "", err
	}
	decision := string(out.Decision)
	span.SetAttributes(attribute.String("mcp.decision", decision))
	return out.Decision == avptypes.DecisionAllow, decision, nil
}

func (a *adapter) allow(w http.ResponseWriter, user, method, tool string) {
	a.logger.Info("allow", "user", user, "method", method, "tool", tool)
	w.WriteHeader(http.StatusOK)
}

func (a *adapter) deny(w http.ResponseWriter, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(api.Denied{Reason: reason})
}

func str(s string) *string { return &s }

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
