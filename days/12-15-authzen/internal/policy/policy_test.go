package policy

import "testing"

func TestAllow(t *testing.T) {
	// 実験2（grown）相当のポリシー
	p := Policy{
		Default: "deny",
		Rules: map[string]Rule{
			"can_read":   {Roles: []string{"reader", "writer", "admin"}},
			"can_write":  {Roles: []string{"writer", "admin"}},
			"can_delete": {Roles: []string{"admin"}},
		},
	}

	cases := []struct {
		name   string
		action string
		roles  []string
		want   bool
	}{
		{"reader が can_read（role で許可）", "can_read", []string{"reader"}, true},
		{"reader が can_write（実験1 で deny）", "can_write", []string{"reader"}, false},
		{"writer が can_write（role で許可・実験2）", "can_write", []string{"writer"}, true},
		{"admin が can_delete（role で許可）", "can_delete", []string{"admin"}, true},
		{"reader が can_delete（deny）", "can_delete", []string{"reader"}, false},
		{"未知の action（default deny）", "can_share", []string{"admin"}, false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := p.Allow(c.action, c.roles); got != c.want {
				t.Errorf("Allow(%q, %v) = %v, want %v", c.action, c.roles, got, c.want)
			}
		})
	}
}
