package downstream

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"yingtian/bridge/internal/rolememory"
)

// Scope is set on the Mac only. A project declaration, the model and the
// original MCP cannot supply a database, user, session, SQL or search mode.
func ScopedID(kind, project, scope string) string {
	hash := sha256.Sum256([]byte(kind + "\x00" + project + "\x00" + scope))
	return fmt.Sprintf("%s-quick-%x", kind, hash[:8])
}

// Never let copying a project or declaration silently attach another scope.
func InProject(s Service, project string) bool {
	kind, field := "", ""
	switch {
	case s.Kind == "memory":
		kind, field = "memory", "role"
	case strings.HasPrefix(s.ID, "wechat-quick-"):
		kind, field = "wechat", "talker"
	default:
		return true
	}
	if len(s.Rules) == 0 {
		return false
	}
	scope, ok := s.Rules[0].Fixed[field].(string)
	return ok && scope != "" && s.ID == ScopedID(kind, project, scope)
}

func memoryRule(role, pin string) Rule {
	return Rule{
		Tool: "memory_search", Mode: "read", Params: []string{"query", "limit"}, Fixed: map[string]any{"role": role},
		Digest: fmt.Sprintf("%x", sha256.Sum256([]byte("ytb/role-search/v1\x00"+role+"\x00"+pin))),
	}
}

func MemoryPreset(project string, role rolememory.Role) (Service, error) {
	s := Service{ID: ScopedID("memory", project, role.ID), Kind: "memory", Profile: "memory", SourceDigest: role.Pin, TimeoutSeconds: 15,
		Rules: []Rule{memoryRule(role.ID, role.Pin)}}
	if !validName.MatchString(project) || Validate(s) != nil {
		return Service{}, errDenied
	}
	return s, nil
}

func validateMemory(s Service) error {
	if s.Kind != "memory" || s.Profile != "memory" || !strings.HasPrefix(s.ID, "memory-quick-") || len(s.ID) != len("memory-quick-")+16 ||
		!validDigest.MatchString(s.SourceDigest) || s.Token != "" || s.CAPEM != "" || s.URL != "" ||
		s.Command != "" || len(s.Args) != 0 || len(s.Rules) != 1 || s.TimeoutSeconds != 15 {
		return errDenied
	}
	r := s.Rules[0]
	role, ok := r.Fixed["role"].(string)
	if !ok || !validName.MatchString(role) || len(r.Fixed) != 1 {
		return errDenied
	}
	expected := memoryRule(role, s.SourceDigest)
	if r.Mode != expected.Mode || r.Tool != expected.Tool || r.Digest != expected.Digest || !slices.Equal(r.Params, expected.Params) {
		return errDenied
	}
	return nil
}

func memoryParams(bound map[string]any) (string, int, bool) {
	q, _ := bound["query"].(string)
	q = strings.TrimSpace(q)
	if q == "" || utf8.RuneCountInString(q) > 160 || len(strings.Fields(q)) > 8 {
		return "", 0, false
	}
	n := 5
	if x, exists := bound["limit"]; exists {
		switch v := x.(type) {
		case json.Number:
			i, e := v.Int64()
			if e != nil || i < 1 || i > 10 {
				return "", 0, false
			}
			n = int(i)
		case int:
			n = v
		case float64:
			if v != float64(int(v)) {
				return "", 0, false
			}
			n = int(v)
		default:
			return "", 0, false
		}
	}
	return q, n, n >= 1 && n <= 10
}

func (m *Manager) memoryRead(ctx context.Context, s Service, bound map[string]any) (any, error) {
	q, n, ok := memoryParams(bound)
	home, e := os.UserHomeDir()
	if !ok || e != nil {
		return nil, errDenied
	}
	ctx, cancel := limit(ctx, s)
	defer cancel()
	gate, _ := m.gates.LoadOrStore("memory:single", make(chan struct{}, 1))
	ch := gate.(chan struct{})
	select {
	case ch <- struct{}{}:
		defer func() { <-ch }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// Deliberately never open a stdio or HTTP session to the live Agent.
	data, e := rolememory.Search(ctx, home, bound["role"].(string), s.SourceDigest, q, n)
	if e != nil {
		return nil, errors.New("岗位记忆只读查询失败。请核对本机服务与岗位范围，来源变更后需重新绑定。")
	}
	b, e := json.Marshal(data)
	if e != nil || len(b) > maxMessage || secretField.Match(b) {
		return nil, errUnsafe
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return map[string]any{"structuredContent": data}, nil
}
