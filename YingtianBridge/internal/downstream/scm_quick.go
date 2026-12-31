package downstream

import (
	"context"
	"errors"
	"os"
	"slices"
)

// Keep the quick service separate from manual registrations and their grants.
const QuickSCMID = "scm-quick-local"

// SCMPreset runs on the private control channel. Only take the endpoint from the
// user's global registration. No project data, headers or bearer are imported.
func SCMPreset(home string) (Service, error) {
	var doc struct {
		Servers map[string]struct {
			URL      string  `toml:"url"`
			Command  *string `toml:"command"`
			Enabled  *bool   `toml:"enabled"`
			Disabled bool    `toml:"disabled"`
		} `toml:"mcp_servers"`
	}
	if err := codexQuickConfig(home, &doc); err != nil {
		return Service{}, err
	}
	source, ok := doc.Servers["scm-local"]
	if !ok || source.Disabled || (source.Enabled != nil && !*source.Enabled) {
		return Service{}, errors.New("本机 Codex 未登记或未启用 scm-local。")
	}
	s := Service{ID: QuickSCMID, Kind: "http", Profile: "scm", URL: source.URL, TimeoutSeconds: 30, Rules: []Rule{}}
	if source.Command != nil || validateQuickSCM(s) != nil {
		return Service{}, errors.New("SCM 快捷绑定需要不含凭据的 HTTPS 服务地址，路径须为 /mcp。")
	}
	return s, nil
}

// CheckQuickSCMSource applies the same local registration check to token
// refreshes as to downstream requests. It never contacts the endpoint.
func CheckQuickSCMSource(s Service) error {
	return checkQuickSCMSource(s)
}

func checkQuickSCMSource(s Service) error {
	home, err := os.UserHomeDir()
	if err == nil {
		current, err := SCMPreset(home)
		if err == nil && s.ID == current.ID && s.URL == current.URL {
			return nil
		}
	}
	return errors.New("本机 SCM 来源已停用或变化，请重新核对后绑定。")
}

// Explicit intersection with the live directory. No actor/grant details from
// get_current_capabilities. No draft inspection, transfers or plan operations,
// even when advertised as reads. The nested operation context is not a scalar.
var quickSCMParams = map[string][]string{
	"scm_search_materials":      {"q", "classification_node_id", "page", "page_size"},
	"scm_get_bom_context":       {"product_version_id", "bom_item_id"},
	"scm_get_material_context":  {"material_id", "material_revision_id", "bom_item_id", "revision_page", "revision_page_size"},
	"scm_list_business_objects": {"object_type", "q", "page", "page_size"},
	"scm_describe_operation":    {"operation_key"},
}

func validateQuickSCM(s Service) error {
	if s.ID != QuickSCMID || s.Kind != "http" || s.Profile != "scm" || s.Command != "" || len(s.Args) != 0 {
		return errDenied
	}
	if _, err := (OAuthConfig{Endpoint: s.URL}).issuer(); err != nil {
		return errDenied
	}
	for _, r := range s.Rules {
		names, ok := quickSCMParams[r.Tool]
		if !ok || r.Mode != "read" || !validDigest.MatchString(r.Digest) || len(r.Fixed) != 0 || len(r.Params) == 0 {
			return errDenied
		}
		for _, name := range r.Params {
			if !slices.Contains(names, name) {
				return errDenied
			}
		}
	}
	return nil
}

// Pydantic emits nullable optional fields as anyOf [T, null].
func quickScalarParam(schema any) bool {
	prop, ok := schema.(map[string]any)
	if !ok {
		return false
	}
	if kind, ok := prop["type"].(string); ok {
		return kind == "string" || kind == "integer"
	}
	parts, _ := prop["anyOf"].([]any)
	if len(parts) != 2 {
		return false
	}
	first, _ := parts[0].(map[string]any)
	second, _ := parts[1].(map[string]any)
	if first["type"] == "null" {
		first, second = second, first
	}
	return (first["type"] == "string" || first["type"] == "integer") && second["type"] == "null"
}

func quickSCMRule(t Tool) (Rule, bool) {
	names, ok := quickSCMParams[t.Name]
	if !ok || t.ReadOnlyHint == nil || !*t.ReadOnlyHint || (t.destructive != nil && *t.destructive) {
		return Rule{}, false
	}
	props, _ := t.InputSchema["properties"].(map[string]any)
	r := Rule{Tool: t.Name, Mode: "read", Digest: t.Digest}
	for _, name := range names {
		if quickScalarParam(props[name]) {
			r.Params = append(r.Params, name)
		}
	}
	if raw, present := t.InputSchema["required"]; present {
		required, ok := raw.([]any)
		if !ok {
			return Rule{}, false
		}
		for _, item := range required {
			name, ok := item.(string)
			if !ok || !slices.Contains(r.Params, name) {
				return Rule{}, false
			}
		}
	}
	return r, len(r.Params) > 0
}

// SCMRules only lists tools under an independent grant. It never queries an
// actual record to test access. Manager.Call checks the digest again on use.
func (m *Manager) SCMRules(ctx context.Context, s Service) ([]Rule, error) {
	if err := validateQuickSCM(s); err != nil {
		return nil, err
	}
	directory, err := m.Tools(ctx, s)
	if err != nil {
		return nil, err
	}
	var rules []Rule
	for _, tool := range directory.([]Tool) {
		if r, ok := quickSCMRule(tool); ok {
			rules = append(rules, r)
		}
	}
	if len(rules) == 0 {
		return nil, errors.New("SCM 目录未提供兼容的只读查询，请核对授权范围和服务版本。")
	}
	s.Rules = rules
	if err := Validate(s); err != nil {
		return nil, err
	}
	return rules, nil
}
