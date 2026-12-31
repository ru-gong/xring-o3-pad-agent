// Package downstream owns separate, short-lived MCP clients. Service and Rule
// are Mac administrator settings. Neither can be supplied by the remote model.
package downstream

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type Service struct {
	ID             string   `json:"id"`
	SourceDigest   string   `json:"sourceDigest,omitempty"`
	ScopeName      string   `json:"scopeName,omitempty"`
	Kind           string   `json:"kind"` // stdio or http
	URL            string   `json:"url,omitempty"`
	Command        string   `json:"command,omitempty"`
	Args           []string `json:"args,omitempty"`
	Rules          []Rule   `json:"rules"`
	Profile        string   `json:"profile,omitempty"`
	Token          string   `json:"token,omitempty"` // Injected over local IPC, never persist.
	CAPEM          string   `json:"caPem,omitempty"`
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty"`
}

type Rule struct {
	Tool   string         `json:"tool"`
	Mode   string         `json:"mode"` // exactly one of read, write
	Params []string       `json:"params,omitempty"`
	Fixed  map[string]any `json:"fixed,omitempty"`
	// Optional hash of the tool schema, description, and annotations as observed
	// over an authenticated connection by the local admin.
	Digest string `json:"digest,omitempty"`
}

var (
	validName      = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$")
	validDigest    = regexp.MustCompile("^[a-f0-9]{64}$")
	sensitive      = regexp.MustCompile("(?i)(token|private.?key|password|secret|authorization|cookie|credential|api.?key|thread.?id|session.?id|agent.?id|approval|lease.?epoch|grant.?id|confirmation|^_meta$|^__|^prototype$|^constructor$)")
	scoped         = regexp.MustCompile("(?i)(path|file|root|directory|folder|url|uri|endpoint|host|tenant|account|workspace|project|chat|talker|database|command|script|shell|binary|executable|sql|^cwd$|^args$|environment|^env$|^headers$)")
	unsafeTool     = regexp.MustCompile("(?i)(^|[_.-])(exec(ute)?|run|terminal|shell|repl|powershell|python|javascript|codeinterpreter|computer|browser|ssh|sudo|script|sql|eval|delegate|dispatch|spawn|install|oauth|grant|authorize|approve)([_.-]|$)")
	mutating       = regexp.MustCompile("(?i)(write|delete|upsert|mutat|update|patch|remove|creat|append|change|mark|send|commit|submit|confirm|refresh|insert|upload|merge|stage|edit|cancel|publish|modify|replace|rename|destroy|revoke|save|add|set_|^set[A-Z])")
	errDenied      = errors.New("MCP 工具或参数范围未获独立授权")
	errCredentials = errors.New("MCP 需要连接器专用凭据")
)

func (s Service) profile() string {
	id := strings.ToLower(strings.ReplaceAll(s.ID, "_", "-"))
	switch {
	case strings.Contains(id, "wechat"):
		return "wechat"
	case id == "scm" || strings.HasPrefix(id, "scm-"):
		return "scm"
	}
	return s.Profile
}

func endpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || strings.ContainsAny(raw, "?#\\") {
		return nil, errors.New("MCP 只允许不含凭据、查询串或锚点的 HTTPS 地址")
	}
	return u, nil
}

// No proxy, cookie jar, automatic redirect, global CA changes, or bearer
// replay at another origin. An explicit PEM replaces the system root set.
func secureClient(pem string) (*http.Client, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if pem != "" {
		cfg.RootCAs = x509.NewCertPool()
		if strings.Contains(pem, "PRIVATE KEY") || !cfg.RootCAs.AppendCertsFromPEM([]byte(pem)) {
			return nil, errors.New("无效的 MCP CA 证书")
		}
	}
	// Keep the idle connection private to this client. Each run creates a new
	// transport and closes its idle connections after session cleanup.
	return &http.Client{
		Transport: &http.Transport{
			TLSClientConfig:        cfg,
			DisableKeepAlives:      false,
			MaxIdleConnsPerHost:    1,
			IdleConnTimeout:        10 * time.Second,
			DisableCompression:     true,
			MaxResponseHeaderBytes: 32 << 10,
			TLSHandshakeTimeout:    8 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

func eligibleServiceID(name string) bool {
	id := strings.ToLower(strings.ReplaceAll(name, "_", "-"))
	return validName.MatchString(name) && id != "node-repl" && id != "computer-use" &&
		id != "agy-powertools-external" && !strings.Contains(id, "agent-memory")
}

// Validate performs no file, network or process operations.
func Validate(s Service) error {
	if !eligibleServiceID(s.ID) || s.TimeoutSeconds < 0 || s.TimeoutSeconds > 120 || len(s.Rules) > 256 {
		return errDenied
	}
	if s.ScopeName != "" && !validScopeName(s) {
		return errDenied
	}
	if s.Kind == "memory" || strings.HasPrefix(s.ID, "memory-quick-") {
		return validateMemory(s)
	}
	if s.SourceDigest != "" && !strings.HasPrefix(s.ID, "wechat-quick-") {
		return errDenied
	}
	switch s.profile() {
	case "", "generic":
	case "wechat":
		if s.Kind != "stdio" {
			return errDenied
		}
	case "scm":
		if s.Kind != "http" {
			return errDenied
		}
	default:
		return errDenied
	}
	switch s.Kind {
	case "stdio":
		if s.Token != "" || s.CAPEM != "" || s.URL != "" || !filepath.IsAbs(s.Command) || filepath.Clean(s.Command) != s.Command || len(s.Args) > 64 {
			return errDenied
		}
		if slices.Contains([]string{"sh", "bash", "zsh", "fish", "osascript", "sudo", "env", "ssh", "curl", "npx", "uvx", "node_repl", "codex", "agy"}, filepath.Base(s.Command)) {
			return errDenied
		}
		for _, arg := range s.Args {
			if len(arg) > 4096 || strings.ContainsRune(arg, 0) || slices.Contains([]string{"-c", "-e", "--eval", "--command", "--exec"}, arg) || sensitive.MatchString(arg) {
				return errDenied
			}
		}
	case "http":
		if s.Command != "" || len(s.Args) != 0 || (s.Token != "" && !safeValue(s.Token)) {
			return errDenied
		}
		if _, err := endpoint(s.URL); err != nil {
			return err
		}
		if _, err := secureClient(s.CAPEM); err != nil {
			return err
		}
	default:
		return errDenied
	}
	seen := map[string]bool{}
	for _, r := range s.Rules {
		if seen[r.Tool] || !allowed(s, r) {
			return fmt.Errorf("%w（请检查工具名、参数与服务类型）", errDenied)
		}
		seen[r.Tool] = true
	}
	if strings.HasPrefix(s.ID, "wechat-quick-") {
		return validateQuickWechat(s)
	}
	if s.ID == "scm-quick-local" {
		return validateQuickSCM(s)
	}
	return nil
}

func allowed(s Service, r Rule) bool {
	if !validName.MatchString(r.Tool) || (r.Mode != "read" && r.Mode != "write") || (r.Digest != "" && !validDigest.MatchString(r.Digest)) {
		return false
	}
	tool := strings.ToLower(r.Tool)
	if unsafeTool.MatchString(tool) || strings.HasPrefix(tool, "memory_") || strings.HasPrefix(tool, "role_") || strings.HasPrefix(tool, "business_") || strings.HasPrefix(tool, "production_") || slices.Contains([]string{"decision_history", "similar_cases"}, tool) {
		return false
	}
	if strings.HasPrefix(tool, "scm_") || s.profile() == "scm" {
		if s.profile() != "scm" || r.Mode != "read" || !slices.Contains([]string{"scm_get_current_capabilities", "scm_search_materials", "scm_get_bom_context", "scm_get_material_context", "scm_list_business_objects", "scm_describe_operation"}, r.Tool) {
			return false
		}
	}
	if strings.HasPrefix(tool, "wechat_") || s.profile() == "wechat" {
		if s.profile() != "wechat" || r.Mode != "read" {
			return false
		}
		switch r.Tool {
		case "wechat_gateway_status":
		case "wechat_search_messages", "wechat_message_context", "wechat_search_with_context", "wechat_chat_timeline":
			chat, _ := r.Fixed["chat"].(string)
			talker, _ := r.Fixed["talker"].(string)
			if (strings.TrimSpace(chat) == "") == (strings.TrimSpace(talker) == "") {
				return false
			}
		default:
			return false
		}
	}
	if r.Mode == "read" && mutating.MatchString(r.Tool) {
		return false
	}
	seen := map[string]bool{}
	for k, v := range r.Fixed {
		if !validName.MatchString(k) || sensitive.MatchString(k) || seen[strings.ToLower(k)] || !scalar(v) {
			return false
		}
		seen[strings.ToLower(k)] = true
	}
	for _, k := range r.Params {
		if !validName.MatchString(k) || sensitive.MatchString(k) || scoped.MatchString(k) || seen[strings.ToLower(k)] {
			return false
		}
		seen[strings.ToLower(k)] = true
	}
	return true
}

func scalar(v any) bool {
	switch v := v.(type) {
	case string:
		return len(v) <= 8192 && !strings.ContainsRune(v, 0)
	case int, int32, int64, uint, uint32, uint64, json.Number, float64, float32, bool:
		return true
	}
	return false
}

func bind(s Service, tool string, args map[string]any, mode string) (Rule, map[string]any, error) {
	if e := Validate(s); e != nil {
		return Rule{}, nil, e
	}
	for _, r := range s.Rules {
		if tool != r.Tool || mode != r.Mode {
			continue
		}
		bound := map[string]any{}
		for k, v := range args {
			if !slices.Contains(r.Params, k) || !scalar(v) {
				return Rule{}, nil, errDenied
			}
			bound[k] = v
		}
		for k, v := range r.Fixed {
			bound[k] = v
		}
		if encoded, e := json.Marshal(bound); e != nil || len(encoded) > 64<<10 {
			return Rule{}, nil, errDenied
		}
		if strings.HasPrefix(s.ID, "wechat-quick-") && !quickWechatArguments(bound) {
			return Rule{}, nil, errDenied
		}
		if s.Kind == "memory" {
			if _, _, ok := memoryParams(bound); !ok {
				return Rule{}, nil, errDenied
			}
		}
		return r, bound, nil
	}
	return Rule{}, nil, errDenied
}

func Check(s Service, tool string, args map[string]any, mode string) error {
	_, _, err := bind(s, tool, args, mode)
	return err
}

func limit(ctx context.Context, s Service) (context.Context, context.CancelFunc) {
	seconds := s.TimeoutSeconds
	if seconds == 0 {
		seconds = 25
	}
	return context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
}

// BoundArguments returns the complete effective arguments, including fixed
// admin scopes. Reviewers must see these, not only the model's arguments.
func BoundArguments(s Service, tool string, args map[string]any, mode string) (map[string]any, error) {
	_, params, e := bind(s, tool, args, mode)
	return params, e
}

// The only extra label in the tablet catalog is the one previewed on Mac.
// Never expose a fixed talker, internal role ID, path or account as a fallback.
func validScopeName(s Service) bool {
	name := s.ScopeName
	if (s.Kind != "memory" && !strings.HasPrefix(s.ID, "wechat-quick-")) || utf8.RuneCountInString(name) > 96 || strings.TrimSpace(name) != name || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }) >= 0 {
		return false
	}
	for _, r := range s.Rules {
		for _, k := range []string{"role", "talker"} {
			if v, ok := r.Fixed[k].(string); ok && (name == v || (k == "talker" && strings.Contains(name, v))) {
				return false
			}
		}
	}
	return true
}
