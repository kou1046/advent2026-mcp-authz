// Command pdp は、AuthZEN Authorization API を話す最小の自作 PDP。
//
// ルーティング・型・ServerInterface は ../../api/openapi.yaml から生成（pdp.gen.go）。
// このファイルで手で書くのは「policy.yaml を見て decision を決める」評価だけ。
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"

	"github.com/kou1046/advent2026-mcp-authz/days/12-15-authzen/internal/policy"
)

// server は ServerInterface（生成）を満たす。状態はロード済みポリシーだけ。
type server struct {
	policy policy.Policy
	self   string // この PDP の URL（discovery 用）
}

var _ ServerInterface = (*server)(nil)

// AccessEvaluation は1件の認可判断。subject の role と action だけ見る。
func (s *server) AccessEvaluation(w http.ResponseWriter, r *http.Request) {
	var req AccessEvaluationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, Error{Message: ptr("invalid JSON")})
		return
	}

	roles := stringsFromProps(req.Subject.Properties, "roles")
	allow := s.policy.Allow(req.Action.Name, roles)

	// 何を聞かれて、何を返したか。subject（roles）と action と decision。
	log.Printf("eval subject=%s action=%s roles=%v -> decision=%t",
		req.Subject.Id, req.Action.Name, roles, allow)

	// 拒否でも 200 で {"decision": false}。
	writeJSON(w, http.StatusOK, Decision{Decision: allow})
}

// GetConfiguration は discovery メタデータ。
func (s *server) GetConfiguration(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, AuthzenConfiguration{
		PolicyDecisionPoint:      s.self,
		AccessEvaluationEndpoint: s.self + "/access/v1/evaluation",
	})
}

func main() {
	policyFile := env("POLICY_FILE", "policy.yaml")
	pol, err := policy.Load(policyFile)
	if err != nil {
		log.Fatal(err)
	}

	addr := env("ADDR", ":9200")
	self := env("SELF_URL", "http://127.0.0.1:9200")

	srv := &server{policy: pol, self: self}
	handler := HandlerFromMux(srv, http.NewServeMux())

	log.Printf("pdp: listening %s (policy=%s)", addr, policyFile)
	log.Fatal(http.ListenAndServe(addr, handler))
}

// stringsFromProps は subject.properties[key]（JSON 配列）を []string に取り出す。
func stringsFromProps(props *map[string]interface{}, key string) []string {
	if props == nil {
		return nil
	}
	v, ok := (*props)[key]
	if !ok {
		return nil
	}
	arr, ok := v.([]interface{})
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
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
