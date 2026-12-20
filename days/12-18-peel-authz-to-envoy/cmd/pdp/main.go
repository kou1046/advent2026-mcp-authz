// Command pdp は、AuthZEN Authorization API を話す最小の自作 PDP。
//
// ルーティング・型・ServerInterface は ../../api/openapi.yaml から生成（pdp.gen.go）。
// このファイルで手で書くのは「受けた AuthZEN リクエストを OpenFGA に流す」ところだけ。
//   - Access Evaluation（点チェック）→ OpenFGA Check
//   - Resource Search（一覧）        → OpenFGA ListObjects
//
// 今回の PDP は、AuthZEN を喋る OpenFGA の薄い proxy。判断ロジックは持たない。
package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/kou1046/advent2026-mcp-authz/days/12-18-peel-authz-to-envoy/internal/fga"
)

// action（AuthZEN）→ relation（OpenFGA）の対応。read は viewer、write は editor、delete は owner。
// モデル側で editor⊃viewer・owner⊃editor なので、owner は write も read も通る。
var relationFor = map[string]string{
	"can_read":   "viewer",
	"can_write":  "editor",
	"can_delete": "owner",
	"can_share":  "owner", // 共有できるのは owner だけ
}

type server struct {
	fga  *fga.Client
	self string // この PDP の URL（discovery 用）

	mu       sync.Mutex
	resolved bool // OpenFGA の store "notes" を引き当て済みか
}

var _ ServerInterface = (*server)(nil)

// ensureResolved は、OpenFGA の store "notes" と model を引き当てる（MCP が作るのを待つ）。
// 1回成功すれば以後はそのまま。失敗（まだ無い）なら error を返し、呼び元は 500 で返す＝PEP は fail-closed。
func (s *server) ensureResolved(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.resolved {
		return nil
	}
	if err := s.fga.Resolve(ctx); err != nil {
		return err
	}
	s.resolved = true
	return nil
}

// AccessEvaluation は点チェック。subject / action / resource を OpenFGA の Check に流す。
func (s *server) AccessEvaluation(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req AccessEvaluationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, Error{Message: ptr("invalid JSON")})
		return
	}
	if err := s.ensureResolved(ctx); err != nil {
		log.Printf("eval: openfga not ready: %v", err)
		writeJSON(w, http.StatusInternalServerError, Error{Message: ptr("openfga not ready")})
		return
	}

	relation, ok := relationFor[req.Action.Name]
	if !ok {
		log.Printf("eval subject=%s action=%s -> decision=false (unknown action)", req.Subject.Id, req.Action.Name)
		writeJSON(w, http.StatusOK, Decision{Decision: false})
		return
	}
	user := "user:" + req.Subject.Id
	object := req.Resource.Type + ":" + req.Resource.Id

	// 「いまの値」は判定側が持つ。呼び手（PEP）に時刻を言わせない＝期限を偽れないように。
	now := time.Now()
	allow, err := s.fga.Check(ctx, user, relation, object, now)
	if err != nil {
		log.Printf("eval: check error: %v", err)
		writeJSON(w, http.StatusInternalServerError, Error{Message: ptr("check failed")})
		return
	}

	log.Printf("eval user=%s action=%s(%s) object=%s now=%s -> decision=%t",
		user, req.Action.Name, relation, object, now.UTC().Format(time.RFC3339), allow)
	writeJSON(w, http.StatusOK, Decision{Decision: allow})
}

// AccessSearchResource は一覧。subject / action / resource.type を OpenFGA の ListObjects に流す。
func (s *server) AccessSearchResource(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req ResourceSearchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, Error{Message: ptr("invalid JSON")})
		return
	}
	if err := s.ensureResolved(ctx); err != nil {
		log.Printf("search: openfga not ready: %v", err)
		writeJSON(w, http.StatusInternalServerError, Error{Message: ptr("openfga not ready")})
		return
	}

	relation, ok := relationFor[req.Action.Name]
	if !ok {
		writeJSON(w, http.StatusOK, ResourceSearchResponse{Results: []Resource{}})
		return
	}
	user := "user:" + req.Subject.Id

	// 一覧でも、判定の瞬間の時刻で condition を評価する＝期限切れの共有は一覧から落ちる。
	now := time.Now()
	objects, err := s.fga.ListObjects(ctx, user, relation, req.Resource.Type, now)
	if err != nil {
		log.Printf("search: list objects error: %v", err)
		writeJSON(w, http.StatusInternalServerError, Error{Message: ptr("list objects failed")})
		return
	}

	// "note:1" を {type: note, id: 1} に割る。
	results := make([]Resource, 0, len(objects))
	for _, o := range objects {
		typ, id, found := strings.Cut(o, ":")
		if !found {
			continue
		}
		results = append(results, Resource{Type: typ, Id: id})
	}

	log.Printf("search user=%s action=%s(%s) type=%s now=%s -> %d resources %v",
		user, req.Action.Name, relation, req.Resource.Type, now.UTC().Format(time.RFC3339), len(results), objects)
	writeJSON(w, http.StatusOK, ResourceSearchResponse{Results: results})
}

// GetConfiguration は discovery メタデータ。評価と検索の両方の口を広告する。
func (s *server) GetConfiguration(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, AuthzenConfiguration{
		PolicyDecisionPoint:      s.self,
		AccessEvaluationEndpoint: s.self + "/access/v1/evaluation",
		ResourceSearchEndpoint:   ptr(s.self + "/access/v1/search/resource"),
	})
}

func main() {
	fgaAPI := env("FGA_API", "http://127.0.0.1:8082")
	fgaClient, err := fga.New(fgaAPI)
	if err != nil {
		log.Fatal(err)
	}

	addr := env("ADDR", ":9200")
	self := env("SELF_URL", "http://127.0.0.1:9200")

	srv := &server{fga: fgaClient, self: self}
	// Envoy ext_authz 用のアダプタ口を足す（/ext_authz/...）。AuthZEN の口（/access/v1/...）はそのまま。
	mux := http.NewServeMux()
	mux.HandleFunc("/ext_authz/", srv.ExtAuthz)
	handler := HandlerFromMux(srv, mux)

	log.Printf("pdp: listening %s (fga=%s) — AuthZEN(/access/v1) ＋ ext_authz アダプタ(/ext_authz)", addr, fgaAPI)
	log.Fatal(http.ListenAndServe(addr, handler))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func ptr[T any](v T) *T { return &v }

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
