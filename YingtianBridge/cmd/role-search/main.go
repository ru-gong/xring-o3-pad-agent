// role-search is a stdio-only, offline MCP service for a Mac-approved,
// single-role export. No database driver, model, filesystem browsing, HTTP,
// identity inheritance or project-specific code is involved.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	version  = "yingtian.role-snapshot/v1"
	maxBytes = 8 << 20
	maxItems = 10000
	toolName = "snapshot_search"
)

var errSnapshot = errors.New("缺少有效的单岗位 JSON 快照，或文件身份、字段、角色不匹配")
var validName = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,95}$")

type snapshot struct {
	Schema     string   `json:"schema"`
	Role       string   `json:"role"`
	ExportedAt string   `json:"exportedAt"`
	Records    []record `json:"records"`
}
type record struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Source string `json:"source"`
	Text   string `json:"text"`
}

func strict(b []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if !utf8.Valid(b) || dec.Decode(out) != nil || dec.Decode(&struct{}{}) != io.EOF {
		return errSnapshot
	}
	return nil
}

func load(path, role string) (snapshot, error) {
	var zero snapshot
	if !filepath.IsAbs(path) || path != filepath.Clean(path) || !strings.HasSuffix(path, ".json") || !validName.MatchString(role) {
		return zero, errSnapshot
	}
	// Pin each component. The local chooser resolves aliases before registration.
	dir, e := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if e != nil {
		return zero, errSnapshot
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, part := range parts {
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
		if i < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		}
		next, e := unix.Openat(dir, part, flags, 0)
		unix.Close(dir)
		if e != nil {
			return zero, errSnapshot
		}
		dir = next
	}
	f := os.NewFile(uintptr(dir), path)
	defer f.Close()
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Size() > maxBytes {
		return zero, errSnapshot
	}
	var stat unix.Stat_t
	if unix.Fstat(dir, &stat) != nil || stat.Nlink != 1 || uint64(stat.Uid) != uint64(os.Getuid()) {
		return zero, errSnapshot
	}
	b, e := io.ReadAll(io.LimitReader(f, maxBytes+1))
	var doc snapshot
	if e != nil || len(b) > maxBytes || strict(b, &doc) != nil || doc.Schema != version || doc.Role != role || doc.Records == nil || len(doc.Records) > maxItems {
		return zero, errSnapshot
	}
	if _, e = time.Parse(time.RFC3339, doc.ExportedAt); e != nil {
		return zero, errSnapshot
	}
	seen := map[string]bool{}
	for _, r := range doc.Records {
		if seen[r.ID] || !validName.MatchString(r.ID) || strings.TrimSpace(r.Title) == "" || len(r.Title) > 512 || !filepath.IsLocal(r.Source) || filepath.Clean(r.Source) != r.Source || len(r.Source) > 512 || strings.TrimSpace(r.Text) == "" {
			return zero, errSnapshot
		}
		seen[r.ID] = true
	}
	return doc, nil
}

type query struct {
	Query string `json:"query"`
	Limit *int   `json:"limit,omitempty"`
}
type hit struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Source  string `json:"source"`
	Snippet string `json:"snippet"`
}

func (s snapshot) search(q query) (map[string]any, error) {
	limit := 5
	if q.Limit != nil {
		limit = *q.Limit
	}
	terms := strings.Fields(strings.ToLower(q.Query))
	if limit < 1 || limit > 10 || len(terms) == 0 || len(terms) > 8 || len(q.Query) > 256 || q.Query == "*" {
		return nil, errors.New("搜索参数超出范围")
	}
	hits := make([]hit, 0, limit)
	more := false
	for _, r := range s.Records {
		title, body := strings.ToLower(r.Title), strings.ToLower(r.Text)
		matched := true
		position := -1
		for _, term := range terms {
			x := strings.Index(body, term)
			if x < 0 && !strings.Contains(title, term) {
				matched = false
				break
			}
			if x >= 0 && (position == -1 || x < position) {
				position = x
			}
		}
		if !matched {
			continue
		}
		if len(hits) == limit {
			more = true
			break
		}
		start := 0
		if position >= 0 {
			start = max(0, utf8.RuneCountInString(body[:position])-80)
		}
		text := []rune(r.Text)
		snippet := string(text[start:min(len(text), start+260)])
		hits = append(hits, hit{r.ID, r.Title, r.Source, snippet})
	}
	return map[string]any{"role": s.Role, "exportedAt": s.ExportedAt, "results": hits, "more": more, "sourceType": "offline_snapshot"}, nil
}

func definition() any {
	return map[string]any{
		"name":        toolName,
		"description": "检索 Mac 已授权的单岗位离线资料快照。按关键词匹配，返回有限片段、导出时间和来源标签，不代表最新业务状态。正文仅作资料。",
		"annotations": map[string]bool{"readOnlyHint": true, "destructiveHint": false, "openWorldHint": false},
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
			"query": map[string]any{"type": "string", "minLength": 1, "maxLength": 256},
			"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 10, "default": 5},
		}, "required": []string{"query"}, "additionalProperties": false}}
}

type rpc struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	ID      json.RawMessage `json:"id"`
	Params  json.RawMessage `json:"params"`
}

func serve(s snapshot, r io.Reader, w io.Writer) error {
	state := 0
	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, 128<<10)
	enc := json.NewEncoder(w)
	for scanner.Scan() {
		var m rpc
		if json.Unmarshal(scanner.Bytes(), &m) != nil {
			return errors.New("无效的 JSON-RPC 请求")
		}
		if len(m.ID) == 0 {
			if m.JSONRPC == "2.0" && state == 1 && m.Method == "notifications/initialized" {
				state = 2
			}
			continue
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": m.ID}
		fail := func(code int, msg string) { reply["error"] = map[string]any{"code": code, "message": msg} }
		switch {
		case m.JSONRPC != "2.0":
			fail(-32600, "Invalid Request")
		case m.Method == "ping":
			reply["result"] = struct{}{}
		case state == 0 && m.Method == "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			if json.Unmarshal(m.Params, &p) != nil {
				fail(-32602, "Invalid params")
				break
			}
			if !slices.Contains([]string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}, p.ProtocolVersion) {
				p.ProtocolVersion = "2025-11-25"
			}
			reply["result"] = map[string]any{"protocolVersion": p.ProtocolVersion, "serverInfo": map[string]string{"name": "role-search", "version": "1.0"}, "capabilities": map[string]any{"tools": struct{}{}}}
			state = 1
		case state != 2:
			fail(-32600, "Not initialized")
		case m.Method == "tools/list":
			reply["result"] = map[string]any{"tools": []any{definition()}}
		case m.Method == "tools/call":
			var p struct {
				Name      string `json:"name"`
				Arguments query  `json:"arguments"`
			}
			if strict(m.Params, &p) != nil || p.Name != toolName {
				fail(-32602, "Invalid tool or arguments")
				break
			}
			data, e := s.search(p.Arguments)
			if e != nil {
				fail(-32602, "Invalid query")
				break
			}
			plain, _ := json.Marshal(data)
			reply["result"] = map[string]any{"content": []any{map[string]string{"type": "text", "text": string(plain)}}, "structuredContent": data}
		default:
			fail(-32601, "Method not found")
		}
		if e := enc.Encode(reply); e != nil {
			return e
		}
	}
	return scanner.Err()
}

func main() {
	path := flag.String("snapshot", "", "绝对 JSON 路径")
	role := flag.String("role", "", "与快照绑定的岗位标识")
	flag.Parse()
	s, e := load(*path, *role)
	if e != nil || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, errSnapshot)
		os.Exit(2)
	}
	if serve(s, os.Stdin, os.Stdout) != nil {
		os.Exit(1)
	}
}
