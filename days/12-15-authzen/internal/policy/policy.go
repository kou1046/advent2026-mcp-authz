// Package policy は、自作 PDP の宣言的ポリシー（policy.yaml）の読み込みと評価。
// 生成物に依存しない純 Go。単体でテストできる。
package policy

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Policy は宣言的ポリシー。action ごとに「満たせば allow」の role。
type Policy struct {
	Default string          `yaml:"default"` // "deny"（既定）/ "allow"
	Rules   map[string]Rule `yaml:"rules"`   // action 名 → 条件
}

// Rule は1つの action の許可条件。roles のどれかに当たれば allow。
type Rule struct {
	Roles []string `yaml:"roles"`
}

// Load は policy.yaml を読む。
func Load(path string) (Policy, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Policy{}, fmt.Errorf("load policy: %w", err)
	}
	var p Policy
	if err := yaml.Unmarshal(b, &p); err != nil {
		return Policy{}, fmt.Errorf("parse policy: %w", err)
	}
	return p, nil
}

// Allow は、action と subject の roles から判断する。
//   - action の rule があり、roles のどれかに当たれば allow。
//   - 当たらない、または rule が無ければ default（通常 deny）。
//
// 判断材料は role と action だけ。resource は見ない（capability レベル）。
func (p Policy) Allow(action string, roles []string) bool {
	if r, ok := p.Rules[action]; ok {
		if anyIn(roles, r.Roles) {
			return true
		}
	}
	return p.Default == "allow"
}

// anyIn は have のどれかが want に含まれるか。
func anyIn(have, want []string) bool {
	set := make(map[string]struct{}, len(have))
	for _, h := range have {
		set[h] = struct{}{}
	}
	for _, w := range want {
		if _, ok := set[w]; ok {
			return true
		}
	}
	return false
}
