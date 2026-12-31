package downstream

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
	"golang.org/x/sys/unix"
)

const (
	wechatLauncher = "/.venv/bin/wechat-codex-mcp"
	wechatResolve  = "wechat_resolve_chat"
	wechatTimeout  = 45
)

var (
	quickWechatID = regexp.MustCompile(`^wechat-quick-[a-f0-9]{16}$`)
	// The CLI treats other strings as display names and resolves those again
	// at query time. A name, even if currently unique, is not a stable grant.
	wechatRawID    = regexp.MustCompile(`^((wxid_|gh_|biz_)[a-zA-Z0-9_.-]+|[a-zA-Z0-9_.-]+@(chatroom|openim))$`)
	wechatSearches = []string{"wechat_search_messages", "wechat_search_with_context"}
	wechatParams   = []string{"keyword", "after", "before", "limit"}
	errWechatSetup = errors.New("微信只读网关不可用或登记已变更。请检查本机 Codex 的微信网关和只读配置，然后重新绑定。")
	errWechatIndex = errors.New("无法读取微信会话索引。请核对本机会话索引或使用准确的会话 ID。")
)

// Only open regular files under an owned, non-writable-by-others directory
// chain. Open each component relative to its parent, refusing symlinks.
func quickFile(home, path string, maxBytes int64) (*os.File, error) {
	if !filepath.IsAbs(home) || filepath.Clean(home) != home || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errDenied
	}
	rel, err := filepath.Rel(home, path)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return nil, errDenied
	}
	fd, err := unix.Open(home, dirFlags, 0)
	if err != nil {
		return nil, errDenied
	}
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		flags := dirFlags
		if i == len(parts)-1 {
			flags &^= unix.O_DIRECTORY
		}
		next, e := unix.Openat(fd, part, flags, 0)
		unix.Close(fd)
		if e != nil {
			return nil, errDenied
		}
		fd = next
		var st unix.Stat_t
		if unix.Fstat(fd, &st) != nil || int(st.Uid) != os.Getuid() || st.Mode&0022 != 0 ||
			(i == len(parts)-1 && (st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Size > maxBytes)) {
			unix.Close(fd)
			return nil, errDenied
		}
	}
	return os.NewFile(uintptr(fd), path), nil
}

// Only the Mac's global registration is consulted. Decode into a narrow
// struct and never return parser errors that might include config lines.
// Future registries should have their own reader here and feed the same
// source validation. Never fall back when the bound registration is disabled.
func codexQuickConfig(home string, value any) error {
	const cap = 2 << 20
	f, err := quickFile(home, filepath.Join(home, ".codex/config.toml"), cap)
	if err != nil {
		return errDenied
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, cap+1))
	if err != nil || len(data) > cap || toml.Unmarshal(data, value) != nil {
		return errDenied
	}
	return nil
}

func wechatAccountStamp(home string) (string, error) {
	// The strict reader uses its own config and existing index. Bridge only
	// checks their metadata, never copies keys or gives the child the real HOME.
	config := filepath.Join(home, ".config/wxcli/config.json")
	state := filepath.Join(home, ".wechat-cli")
	var stamp string
	for _, path := range []string{config, state} {
		canonical, e := filepath.EvalSymlinks(path)
		if e != nil || canonical != path {
			return "", errWechatSetup
		}
		info, e := os.Lstat(path)
		if e != nil || info.Mode().Perm()&0022 != 0 {
			return "", errWechatSetup
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || int(st.Uid) != os.Getuid() ||
			(path == state && !info.IsDir()) ||
			(path == config && (!info.Mode().IsRegular() || st.Nlink != 1 || info.Mode().Perm()&0077 != 0)) {
			return "", errWechatSetup
		}
		if path == config {
			// In-place refreshes are allowed. Replacement requires rebinding.
			stamp = fmt.Sprintf("%d:%d", st.Dev, st.Ino)
		}
	}
	return stamp, nil
}

func wechatSource(home, id string) (Service, error) {
	var doc struct {
		Servers struct {
			Wechat struct {
				Command  string   `toml:"command"`
				URL      string   `toml:"url"`
				Enabled  *bool    `toml:"enabled"`
				Disabled bool     `toml:"disabled"`
				Args     []string `toml:"args"`
				Env      struct {
					CLI    string `toml:"WECHAT_CODEX_CLI"`
					Policy string `toml:"WECHAT_CODEX_POLICY"`
				} `toml:"env"`
			} `toml:"local-wechat-readonly"`
		} `toml:"mcp_servers"`
	}
	if codexQuickConfig(home, &doc) != nil {
		return Service{}, errWechatSetup
	}
	src := doc.Servers.Wechat
	root, ok := strings.CutSuffix(src.Command, wechatLauncher)
	if !ok || src.Disabled || (src.Enabled != nil && !*src.Enabled) || src.URL != "" || len(src.Args) > 0 ||
		src.Env.CLI != filepath.Join(root, "bin/wechat-cli") || src.Env.Policy != filepath.Join(root, "service-policy.json") ||
		strings.IndexFunc(src.Command, unicode.IsControl) >= 0 {
		return Service{}, errWechatSetup
	}
	// Pin gateway and CLI artifacts, not credentials, history or user data.
	py := filepath.Join(root, ".venv/bin/python")
	interpreter, err := filepath.EvalSymlinks(py)
	if err != nil || !strings.HasPrefix(filepath.Base(interpreter), "python") {
		return Service{}, errWechatSetup
	}
	stamp, err := wechatAccountStamp(home)
	if err != nil {
		return Service{}, err
	}
	hash := sha256.New()
	fmt.Fprintf(hash, "account:%s\x00", stamp)
	for i, path := range []string{src.Command, src.Env.CLI, interpreter, src.Env.Policy, filepath.Join(root, "bin/libWCDB.dylib"),
		filepath.Join(root, "src/wechat_codex_gateway/__init__.py"), filepath.Join(root, "src/wechat_codex_gateway/gateway.py"),
		filepath.Join(root, "src/wechat_codex_gateway/server.py")} {
		const max = 64 << 20
		f, err := quickFile(home, path, max)
		if err != nil {
			return Service{}, errWechatSetup
		}
		stat, e := f.Stat()
		if e != nil || (i < 3 && stat.Mode()&0100 == 0) {
			f.Close()
			return Service{}, errWechatSetup
		}
		// quickFile checks the resolved interpreter stays under this home
		// with trusted ownership and permissions. Allow Python patch updates.
		if path == interpreter {
			f.Close()
			continue
		}
		if i == 0 {
			expected := "#!" + py + "\n"
			header := make([]byte, len(expected))
			if _, e := f.ReadAt(header, 0); e != nil || string(header) != expected {
				f.Close()
				return Service{}, errWechatSetup
			}
		}
		fmt.Fprintf(hash, "%s\x00%d\x00", path, stat.Size())
		n, e := io.Copy(hash, io.LimitReader(f, max+1))
		f.Close()
		if e != nil || n != stat.Size() {
			return Service{}, errWechatSetup
		}
	}
	return Service{ID: id, Kind: "stdio", Profile: "wechat", Command: src.Command, SourceDigest: fmt.Sprintf("%x", hash.Sum(nil)), TimeoutSeconds: wechatTimeout}, nil
}

// Called before starting or reusing a sandboxed process. A manually configured
// service cannot opt into these paths without passing the same pin checks.
func quickWechatEnvironment(s Service) ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil || validateQuickWechat(s) != nil {
		return nil, errWechatSetup
	}
	now, err := wechatSource(home, s.ID)
	if err != nil || now.Command != s.Command || now.SourceDigest != s.SourceDigest {
		return nil, errWechatSetup
	}
	config := filepath.Join(home, ".config/wxcli/config.json")
	state := filepath.Join(home, ".wechat-cli")
	root := strings.TrimSuffix(now.Command, wechatLauncher)
	return []string{"WECHAT_CODEX_CLI=" + filepath.Join(root, "bin/wechat-cli"), "WECHAT_CODEX_POLICY=" + filepath.Join(root, "service-policy.json"),
		"WECHAT_CLI_CONFIG=" + config, "WECHAT_CLI_STATE_DIR=" + state, "WECHAT_CLI_DISABLE_AUTO_REFRESH=1"}, nil
}

func validWechatTalker(id string) bool {
	return len(id) <= 128 && wechatRawID.MatchString(id)
}

func validateQuickWechat(s Service) error {
	if !quickWechatID.MatchString(s.ID) || s.Profile != "wechat" || s.Kind != "stdio" ||
		!strings.HasSuffix(s.Command, wechatLauncher) || len(s.Args) != 0 || !validDigest.MatchString(s.SourceDigest) ||
		s.TimeoutSeconds != wechatTimeout || (len(s.Rules) != 0 && len(s.Rules) != len(wechatSearches)) {
		return errDenied
	}
	// No rules during local tools/list. Only the two exact, pinned, same-chat
	// rules can ever be attached to a project.
	for i, r := range s.Rules {
		talker, _ := r.Fixed["talker"].(string)
		if r.Mode != "read" || r.Tool != wechatSearches[i] || !validDigest.MatchString(r.Digest) ||
			!slices.Equal(r.Params, wechatParams) || len(r.Fixed) != 1 || !validWechatTalker(talker) ||
			s.Rules[0].Fixed["talker"] != talker {
			return errDenied
		}
	}
	return nil
}

func quickWechatArguments(bound map[string]any) bool {
	keyword, _ := bound["keyword"].(string)
	if strings.TrimSpace(keyword) == "" || utf8.RuneCountInString(keyword) > 200 {
		return false
	}
	for _, k := range []string{"after", "before"} {
		if val, ok := bound[k]; ok {
			s, ok := val.(string)
			if !ok || len(s) > 64 || strings.IndexFunc(s, unicode.IsControl) >= 0 {
				return false
			}
		}
	}
	if n, ok := bound["limit"]; ok {
		b, e := json.Marshal(n)
		count, err := strconv.Atoi(string(b))
		if e != nil || err != nil || count < 1 || count > 10 {
			return false
		}
	} else {
		bound["limit"] = 5
	}
	return true
}

func wechatTool(tools []Tool, name string, params ...string) (Tool, error) {
	for _, t := range tools {
		if t.Name != name {
			continue
		}
		if t.ReadOnlyHint == nil || !*t.ReadOnlyHint || t.destructive == nil || *t.destructive ||
			!validDigest.MatchString(t.Digest) {
			return Tool{}, errUnsafe
		}
		props, _ := t.InputSchema["properties"].(map[string]any)
		for _, p := range params {
			if !quickScalarParam(props[p]) {
				return Tool{}, errUnsafe
			}
		}
		if raw, ok := t.InputSchema["required"]; ok {
			mandatory, ok := raw.([]any)
			if !ok {
				return Tool{}, errUnsafe
			}
			for _, item := range mandatory {
				key, ok := item.(string)
				if !ok || !slices.Contains(params, key) {
					return Tool{}, errUnsafe
				}
			}
		}
		return t, nil
	}
	return Tool{}, errUnsafe
}

type WechatChoice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Pin  string `json:"pin"`
}

// WechatChoices is a local-only operation initiated from the Mac picker.
// Resolve metadata only, without opening any preview or message tool.
func (m *Manager) WechatChoices(ctx context.Context, home, query string) ([]WechatChoice, error) {
	query = strings.TrimSpace(query)
	if query == "" || utf8.RuneCountInString(query) > 100 || strings.IndexFunc(query, unicode.IsControl) >= 0 {
		return nil, errors.New("请输入联系人、群名或准确的会话 ID（最多 100 字）。")
	}
	s, err := wechatSource(home, "wechat-quick-0000000000000000")
	if err != nil {
		return nil, err
	}
	if validWechatTalker(query) {
		return []WechatChoice{{ID: query, Pin: s.SourceDigest, Name: "手动指定的会话 ID（未核验）"}}, nil
	}
	result, err := m.run(ctx, s, func(ctx context.Context, c *session, tools []Tool) (any, error) {
		if _, e := wechatTool(tools, wechatResolve, "query", "limit"); e != nil {
			return nil, e
		}
		var reply struct {
			IsError           bool
			StructuredContent struct {
				OK   bool
				Data struct {
					Candidates []struct {
						Username    string
						DisplayName string `json:"display_name"`
					}
				}
			}
		}
		params := map[string]any{"name": wechatResolve, "arguments": map[string]any{"query": query, "limit": 8}}
		if e := c.request(ctx, "tools/call", params, &reply); e != nil || reply.IsError || !reply.StructuredContent.OK ||
			len(reply.StructuredContent.Data.Candidates) > 8 {
			return nil, errWechatIndex
		}
		choices := []WechatChoice{}
		seen := map[string]bool{}
		for _, item := range reply.StructuredContent.Data.Candidates {
			if !validWechatTalker(item.Username) || seen[item.Username] {
				continue
			}
			name := strings.Map(func(c rune) rune {
				if unicode.IsControl(c) || unicode.Is(unicode.Bidi_Control, c) {
					return -1
				}
				return c
			}, item.DisplayName)
			if len(name) > 512 || strings.TrimSpace(name) == "" {
				name = item.Username
			}
			choices = append(choices, WechatChoice{ID: item.Username, Name: name, Pin: s.SourceDigest})
			seen[item.Username] = true
		}
		if _, err := quickWechatEnvironment(s); err != nil {
			return nil, err
		}
		return choices, nil
	})
	if err != nil {
		return nil, err
	}
	return result.([]WechatChoice), nil
}

func (m *Manager) WechatPreset(ctx context.Context, home, serviceID, talker string) (Service, error) {
	if !quickWechatID.MatchString(serviceID) || !validWechatTalker(talker) {
		return Service{}, errDenied
	}
	s, err := wechatSource(home, serviceID)
	if err != nil {
		return Service{}, err
	}
	// Validate both definitions before the session can return to the pool.
	result, err := m.run(ctx, s, func(_ context.Context, _ *session, tools []Tool) (any, error) {
		for _, name := range wechatSearches {
			t, e := wechatTool(tools, name, "talker", "keyword", "after", "before", "limit")
			if e != nil {
				return nil, e
			}
			s.Rules = append(s.Rules, Rule{Tool: name, Mode: "read", Digest: t.Digest, Params: slices.Clone(wechatParams), Fixed: map[string]any{"talker": talker}})
		}
		if err := Validate(s); err != nil {
			return nil, err
		}
		return s, nil
	})
	if err != nil {
		return Service{}, err
	}
	return result.(Service), nil
}

// Return only scoped snippets. The gateway's text mirror, chat metadata,
// secondary payloads, quoted messages, IDs and diagnostics are not forwarded.
var wechatPrivateText = regexp.MustCompile(`(?i)(wxid_|gh_|biz_)[a-z0-9_.-]+|[a-z0-9_.-]+@(chatroom|openim)|(?:file://|/(?:Users|Volumes|private|var|tmp|home|root|Library|Applications)/|~/)[^\s<>"]*`)

func wechatObject(v any) map[string]any {
	obj, _ := v.(map[string]any)
	return obj
}

func wechatSnippet(input any, talker string) (map[string]any, error) {
	msg := wechatObject(input)
	if wechatObject(msg["id"])["talker"] != talker {
		return nil, errUnsafe
	}
	if chat, ok := msg["chat"]; ok && wechatObject(chat)["talker"] != talker {
		return nil, errUnsafe
	}
	if raw, ok := msg["talker"]; ok && raw != talker {
		return nil, errUnsafe
	}
	out := map[string]any{}
	text, _ := msg["text"].(string)
	if text == "" {
		text, _ = msg["match"].(string)
	}
	for _, k := range []string{"is_from_me", "text_truncated"} {
		if b, ok := msg[k].(bool); ok {
			out[k] = b
		}
	}
	const maxRunes = 800
	redacted := []rune(wechatPrivateText.ReplaceAllString(text, "[隐去]"))
	if len(redacted) > maxRunes || utf8.RuneCountInString(text) > maxRunes {
		out["text_truncated"] = true
	}
	out["text"] = string(redacted[:min(len(redacted), maxRunes)])
	if sender, ok := msg["sender"].(string); ok && sender != "" && sender != msg["sender_wxid"] && sender != talker && len(sender) < 256 &&
		!wechatPrivateText.MatchString(sender) && strings.IndexFunc(sender, unicode.IsControl) < 0 {
		out["sender"] = sender
	}
	if stamp, ok := msg["time_iso"].(string); ok {
		if t, err := time.Parse(time.RFC3339, stamp); err == nil {
			out["time_iso"] = t.Format(time.RFC3339)
		}
	}
	if role, ok := msg["context_role"].(string); ok && slices.Contains([]string{"before", "after", "anchor", "search_hit"}, role) {
		out["context_role"] = role
	}
	return out, nil
}

// Agent messages have id.talker. Search hits wrap a message plus an optional
// context window. Reject the whole answer on any missing or mismatched scope.
func wechatSnippets(rows any, talker string, maximum int) ([]map[string]any, error) {
	list, ok := rows.([]any)
	if !ok || len(list) > maximum {
		return nil, errUnsafe
	}
	out := make([]map[string]any, 0, len(list))
	for _, row := range list {
		msg, err := wechatSnippet(row, talker)
		if err != nil {
			return nil, err
		}
		out = append(out, msg)
	}
	return out, nil
}

func wechatFiltered(tool string, bound, reply map[string]any) (map[string]any, error) {
	talker, _ := bound["talker"].(string)
	n, err := strconv.Atoi(fmt.Sprint(bound["limit"]))
	data := wechatObject(reply["data"])
	query := wechatObject(data["query"])
	expected := "search"
	if tool == "wechat_search_with_context" {
		expected = "search_with_context"
	}
	if !validWechatTalker(talker) || err != nil || n < 1 || n > 10 || !slices.Contains(wechatSearches, tool) ||
		reply["ok"] != true || reply["tool"] != expected || query["chat"] != talker {
		return nil, errUnsafe
	}
	if tool == "wechat_search_messages" {
		messages, err := wechatSnippets(data["messages"], talker, n)
		if err != nil {
			return nil, err
		}
		return map[string]any{"messages": messages}, nil
	}
	hits, ok := data["hits"].([]any)
	if !ok || len(hits) > n {
		return nil, errUnsafe
	}
	out := make([]map[string]any, 0, len(hits))
	for i, h := range hits {
		hit := wechatObject(h)
		if wechatObject(hit["anchor_id"])["talker"] != talker {
			return nil, errUnsafe
		}
		msg, err := wechatSnippet(hit["message"], talker)
		if err != nil {
			return nil, err
		}
		entry := map[string]any{"message": msg}
		if window, ok := hit["context"]; ok {
			ctx := wechatObject(window)
			q := wechatObject(ctx["query"])
			// The pinned gateway expands at most 3 hits by 5 messages each side.
			if i >= 3 || q["talker"] != talker || wechatObject(q["anchor"])["talker"] != talker {
				return nil, errUnsafe
			}
			messages, err := wechatSnippets(ctx["messages"], talker, 11)
			if err != nil {
				return nil, err
			}
			entry["context"] = map[string]any{"messages": messages}
		}
		out = append(out, entry)
	}
	return map[string]any{"hits": out}, nil
}

func quickWechatReply(s Service, tool string, bound, reply map[string]any) (any, error) {
	out, err := wechatFiltered(tool, bound, reply)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(out)
	if err != nil || secretField.Match(raw) {
		return nil, errUnsafe
	}
	// Also fail if the OS account config was rotated while the tool ran.
	if _, err := quickWechatEnvironment(s); err != nil {
		return nil, err
	}
	return map[string]any{"structuredContent": out}, nil
}
