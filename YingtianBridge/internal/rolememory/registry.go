// Package rolememory queries the local, indexed portion of one approved role.
// It has no Agent session. It never starts the MCP, syncs a registry, fills in
// prior conversations, refreshes an index, or writes retrieval history.
package rolememory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
	"go.yaml.in/yaml/v3"
	"golang.org/x/sys/unix"
)

type Role struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Pin  string `json:"pin"`
}

var (
	denied     = errors.New("岗位记忆来源不可用或授权范围已变化，请在 Mac 核对后重新绑定")
	identifier = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)
	// Accept only the primary local installation's implicit Unix socket. Never
	// interpret an arbitrary DSN, env override, host, credential or URL option.
	databaseURL = regexp.MustCompile(`^postgres(?:ql)?:///([a-zA-Z_][a-zA-Z0-9_]{0,62})$`)
)

type registration struct {
	Servers map[string]struct {
		Enabled       *bool    `toml:"enabled"`
		Disabled      bool     `toml:"disabled"`
		DisabledTools []string `toml:"disabled_tools"`
		EnabledTools  []string `toml:"enabled_tools"`
		Tools         map[string]struct {
			Enabled  *bool `toml:"enabled"`
			Disabled bool  `toml:"disabled"`
		} `toml:"tools"`
		Command string   `toml:"command"`
		Args    []string `toml:"args"`
		URL     string   `toml:"url"`
		Env     struct {
			Path string `toml:"AGENT_MEMORY_CONFIG"`
		} `toml:"env"`
	} `toml:"mcp_servers"`
}

type settings struct {
	Disabled bool
	Enabled  bool
	Status   string
	Registry struct {
		Agents  string `yaml:"agents_file"`
		Sources string `yaml:"sources_file"`
	}
	Database struct {
		Schema string
		URL    string `yaml:"default_url"`
	}
	Access map[string][]string `yaml:"sensitive_classification_access"`
}

// Validate that a routed identity exists. Do not keep or forward any session
// identifier, nor impersonate a role by passing one to the original MCP.
type routed bool

func (ok *routed) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.SequenceNode {
		return denied
	}
	for _, v := range n.Content {
		if v.Kind != yaml.ScalarNode || v.ShortTag() != "!!str" || strings.TrimSpace(v.Value) == "" {
			return denied
		}
	}
	*ok = len(n.Content) > 0
	return nil
}

type agent struct {
	Routed      routed `yaml:"thread_ids"`
	Disabled    bool
	ID          string `yaml:"agent_id"`
	Name        string `yaml:"display_name"`
	Namespace   string `yaml:"primary_namespace"`
	Enabled     *bool
	Semantic    *bool `yaml:"semantic_memory_enabled"`
	RoutingOnly bool  `yaml:"dual_routing_only"`
	Lifecycle   string
	Sources     []string `yaml:"source_ids"`
}

type source struct {
	Enabled        *bool
	Disabled       bool
	Type           string `yaml:"source_type"`
	ID             string `yaml:"source_id"`
	Owner          string `yaml:"owner_agent_id"`
	Namespace      string
	Classification string
	Semantic       *bool `yaml:"semantic_index"`
	Ingestion      string
	IngestMode     string `yaml:"ingest_mode"`
}

type scope struct {
	Role
	database  string
	namespace string
	classes   []string
	sources   map[string]string // exact allowed source ID -> classification
}

type fileStamp struct {
	path     string
	dev, ino uint64
	size     int64
	mtime    unix.Timespec
}

// Keep a single local registration, never the raw TOML or YAML. The first
// stamp is the registration that determines the other three paths.
type registrySnapshot struct {
	envID   string
	files   [4]fileStamp
	command string
	scopes  []scope
}

var registryCache struct {
	sync.Mutex
	entry *registrySnapshot
}

// metadata walks without following links, including intermediate directories.
// Neither a project declaration nor a caller-supplied path participates.
func metadata(home, path string, checkOnly bool) ([]byte, fileStamp, error) {
	if !filepath.IsAbs(home) || filepath.Clean(home) != home || home == "/" ||
		filepath.Clean(path) != path || !strings.HasPrefix(path, home+"/") {
		return nil, fileStamp{}, denied
	}
	const flags = unix.O_RDONLY | unix.O_NONBLOCK | unix.O_CLOEXEC | unix.O_NOFOLLOW
	dir, e := unix.Open(home, flags|unix.O_DIRECTORY, 0)
	if e != nil {
		return nil, fileStamp{}, denied
	}
	var st unix.Stat_t
	parts := strings.Split(strings.TrimPrefix(path, home+"/"), "/")
	for i, part := range parts {
		f := flags
		if i < len(parts)-1 {
			f |= unix.O_DIRECTORY
		}
		next, e := unix.Openat(dir, part, f, 0)
		unix.Close(dir)
		if e != nil {
			return nil, fileStamp{}, denied
		}
		if unix.Fstat(next, &st) != nil || int(st.Uid) != os.Geteuid() || st.Mode&0022 != 0 ||
			i == len(parts)-1 && (st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Size <= 0 || st.Size > 2<<20) {
			unix.Close(next)
			return nil, fileStamp{}, denied
		}
		dir = next
	}
	file := os.NewFile(uintptr(dir), "registry")
	defer file.Close()
	stamp := fileStamp{path, uint64(st.Dev), st.Ino, st.Size, st.Mtim}
	if checkOnly {
		return nil, stamp, nil
	}
	b, e := io.ReadAll(io.LimitReader(file, (2<<20)+1))
	// Do not cache a read that raced an in-place update.
	var after unix.Stat_t
	if e != nil || int64(len(b)) != st.Size || unix.Fstat(dir, &after) != nil ||
		st.Size != after.Size || st.Mtim != after.Mtim || st.Uid != after.Uid || st.Mode != after.Mode || st.Nlink != after.Nlink {
		return nil, fileStamp{}, denied
	}
	return b, stamp, nil
}

func enabled(v *bool) bool { return v == nil || *v }

func (s source) readableBy(a agent) bool {
	return enabled(s.Enabled) && !s.Disabled && enabled(s.Semantic) &&
		!strings.HasPrefix(s.ID, "chat_history__") && s.Type != "codex_thread_history" &&
		s.Owner == a.ID && s.Namespace == a.Namespace && slices.Contains(a.Sources, s.ID) &&
		(s.Ingestion == "" || s.Ingestion == "document") && (s.IngestMode == "" || s.IngestMode == "document")
}

func IsRoleMemoryServiceID(name string) bool {
	if custom := strings.TrimSpace(os.Getenv("YTB_ROLE_MEMORY_MCP")); custom != "" {
		normCustom := strings.ToLower(strings.ReplaceAll(custom, "_", "-"))
		return identifier.MatchString(custom) && strings.Contains(normCustom, "agent-memory") && name == custom
	}
	norm := strings.ToLower(strings.ReplaceAll(name, "_", "-"))
	return identifier.MatchString(name) && (norm == "agent-memory" || strings.HasSuffix(norm, "-agent-memory"))
}

func (s *registrySnapshot) valid(home, config string) bool {
	if s == nil || s.files[0].path != config || s.envID != strings.TrimSpace(os.Getenv("YTB_ROLE_MEMORY_MCP")) {
		return false
	}
	for _, want := range s.files {
		if _, got, err := metadata(home, want.path, true); err != nil || got != want {
			return false
		}
	}
	_, _, err := metadata(home, s.command, true)
	return err == nil
}

func registry(home string) ([]scope, error) {
	registryCache.Lock()
	defer registryCache.Unlock()
	config := filepath.Join(home, ".codex/config.toml")
	entry := registryCache.entry
	if !entry.valid(home, config) {
		registryCache.entry = nil
		entry = &registrySnapshot{}
		scopes, err := entry.parse(home, config)
		if err != nil {
			return nil, err
		}
		entry.scopes = scopes
		registryCache.entry = entry
	}
	out := slices.Clone(entry.scopes)
	for i := range out {
		out[i].classes = slices.Clone(out[i].classes)
		out[i].sources = maps.Clone(out[i].sources)
	}
	return out, nil
}

func (s *registrySnapshot) parse(home, config string) ([]scope, error) {
	var cfg registration
	b, stamp, e := metadata(home, config, false)
	if e != nil || toml.Unmarshal(b, &cfg) != nil {
		return nil, denied
	}
	s.envID = strings.TrimSpace(os.Getenv("YTB_ROLE_MEMORY_MCP"))
	s.files[0] = stamp
	var matched []string
	for name := range cfg.Servers {
		if IsRoleMemoryServiceID(name) {
			matched = append(matched, name)
		}
	}
	if len(matched) != 1 {
		return nil, denied
	}
	srv, ok := cfg.Servers[matched[0]]
	conf := srv.Env.Path
	root := filepath.Dir(filepath.Dir(conf))
	tool := srv.Tools["memory_search"]
	if !ok || !enabled(srv.Enabled) || srv.Disabled || !enabled(tool.Enabled) || tool.Disabled ||
		slices.Contains(srv.DisabledTools, "memory_search") || srv.EnabledTools != nil && !slices.Contains(srv.EnabledTools, "memory_search") ||
		srv.URL != "" || len(srv.Args) != 0 ||
		conf != filepath.Join(root, "config/agent-memory.yaml") ||
		srv.Command != filepath.Join(root, ".venv/bin/agent-memory-mcp") {
		return nil, denied
	}
	if _, _, e = metadata(home, srv.Command, true); e != nil {
		return nil, denied
	}
	s.command = srv.Command
	var main settings
	var roles struct{ Agents []agent }
	var records struct{ Sources []source }
	files := []string{"agent-memory.yaml", "agent-registry.yaml", "source-registry.yaml"}
	// Pin the exact source and access metadata, never a password, session or
	// copy of the Agent configuration in the policy. Rebinding is local-only.
	hash := sha256.New()
	fmt.Fprintf(hash, "ytb:rolememory:1\x00%s\x00", conf)
	for i, out := range []any{&main, &roles, &records} {
		b, s.files[i+1], e = metadata(home, filepath.Join(root, "config", files[i]), false)
		dec := yaml.NewDecoder(bytes.NewReader(b))
		if e != nil || dec.Decode(out) != nil || dec.Decode(&struct{}{}) != io.EOF {
			return nil, denied
		}
		hash.Write(b)
		hash.Write([]byte{0})
	}
	db := databaseURL.FindStringSubmatch(main.Database.URL)
	if len(db) != 2 || main.Disabled || !main.Enabled || !slices.Contains([]string{"shadow", "active", "production"}, main.Status) ||
		main.Database.Schema != "agent_memory" ||
		strings.TrimPrefix(main.Registry.Agents, "./") != files[1] || strings.TrimPrefix(main.Registry.Sources, "./") != files[2] ||
		len(roles.Agents) > 256 || len(records.Sources) > 4096 {
		return nil, denied
	}
	used := map[string]bool{}
	for _, s := range records.Sources {
		if s.ID == "" || used[s.ID] {
			return nil, denied
		}
		used[s.ID] = true
	}
	ids, namespaces := map[string]bool{}, map[string]bool{}
	out := []scope{}
	for _, a := range roles.Agents {
		if a.ID == "" || ids[a.ID] || a.Namespace == "" || namespaces[a.Namespace] {
			return nil, denied
		}
		ids[a.ID], namespaces[a.Namespace] = true, true
		if !bool(a.Routed) || a.Disabled || !enabled(a.Enabled) || !enabled(a.Semantic) || a.RoutingOnly || a.Lifecycle != "" && a.Lifecycle != "active" {
			continue
		}
		if !identifier.MatchString(a.ID) || !identifier.MatchString(a.Namespace) || !strings.HasPrefix(a.Namespace, "agent.") ||
			strings.TrimSpace(a.Name) == "" || utf8.RuneCountInString(a.Name) > 96 || strings.IndexFunc(a.Name, unicode.IsControl) >= 0 {
			continue
		}
		sc := scope{Role: Role{ID: a.ID, Name: a.Name}, database: db[1], namespace: a.Namespace, sources: map[string]string{}}
		for _, class := range []string{"internal", "commercial_confidential", "technical_restricted", "legal_restricted", "people_restricted"} {
			grants, restricted := main.Access[class]
			if !restricted && !strings.HasSuffix(class, "_restricted") || slices.Contains(grants, a.ID) {
				sc.classes = append(sc.classes, class)
			}
		}
		for _, s := range records.Sources {
			if !s.readableBy(a) {
				continue
			}
			if s.Classification == "" {
				s.Classification = "internal"
			}
			if slices.Contains(sc.classes, s.Classification) {
				sc.sources[s.ID] = s.Classification
			}
		}
		sc.Pin = fmt.Sprintf("%x", sha256.Sum256(append(hash.Sum(nil), a.ID...)))
		out = append(out, sc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// List is for Mac administration only. No database or business documents are opened.
func List(ctx context.Context, home string) ([]Role, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	scopes, e := registry(home)
	if e != nil {
		return nil, e
	}
	out := make([]Role, len(scopes))
	for i, s := range scopes {
		out[i] = s.Role
	}
	return out, nil
}

func resolve(home, roleID, pin string) (scope, error) {
	scopes, e := registry(home)
	if e != nil {
		return scope{}, e
	}
	for _, role := range scopes {
		if role.ID == roleID && role.Pin == pin {
			return role, nil
		}
	}
	return scope{}, denied
}
