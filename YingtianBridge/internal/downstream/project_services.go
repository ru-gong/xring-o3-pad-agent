package downstream

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"golang.org/x/sys/unix"
)

const (
	manifestLimit = 256 << 10
	serviceLimit  = 128
)

// ProjectServices contains local suggestions only, never connection settings.
type ProjectServices struct {
	Names  []string `json:"names"`
	Issues []string `json:"issues"`
}

// DiscoverProject runs only on the private control pipe. A project cannot
// register a service, supply its launch settings, or authorize itself.
func DiscoverProject(root string) ProjectServices {
	out := ProjectServices{Names: []string{}, Issues: []string{}}
	fd, err := openProjectRoot(root)
	if err != nil {
		out.Issues = append(out.Issues, "无法读取项目目录，请核对路径及权限。")
		return out
	}
	defer unix.Close(fd)

	enabled := make(map[string]bool)
	for _, source := range []struct{ path, section string }{
		{".mcp.json", "mcpServers"},
		{".vscode/mcp.json", "servers"},
		{".codex/config.toml", "mcp_servers"},
	} {
		data, err := readManifest(fd, source.path)
		if errors.Is(err, unix.ENOENT) {
			continue
		}
		if err != nil {
			out.Issues = append(out.Issues, source.path+" 无法安全读取或超过 256 KiB，已跳过。")
			continue
		}
		names, ok := manifestNames(data, source.section)
		if !ok {
			// Decoder errors may include lines from the file. Never return those.
			out.Issues = append(out.Issues, source.path+" 格式不受支持，已跳过。")
			continue
		}
		for id, on := range names {
			if !eligibleServiceID(id) {
				continue
			}
			// If manifests conflict, an explicit opt-out wins.
			prev, seen := enabled[id]
			enabled[id] = on && (!seen || prev)
		}
		if len(enabled) > serviceLimit {
			out.Issues = append(out.Issues, "项目声明超过 128 个服务，请手动选择。")
			return out
		}
	}
	for id, on := range enabled {
		if on {
			out.Names = append(out.Names, id)
		}
	}
	sort.Strings(out.Names)
	return out
}

const dirFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK

func openProjectRoot(root string) (int, error) {
	home, _ := os.UserHomeDir()
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || root == "/" ||
		root == "/Users" || root == home || root == filepath.Join(home, "Documents") ||
		root == filepath.Join(home, "Desktop") || strings.HasPrefix(root+"/", filepath.Join(home, "Library")+"/") {
		return -1, errDenied
	}
	fd, err := unix.Open("/", dirFlags, 0)
	if err != nil {
		return -1, err
	}
	for _, part := range strings.Split(root[1:], "/") {
		if strings.HasPrefix(part, ".") || strings.HasPrefix(strings.ToLower(part), "yingtianpad-") {
			unix.Close(fd)
			return -1, errDenied
		}
		next, err := unix.Openat(fd, part, dirFlags, 0)
		unix.Close(fd)
		if err != nil {
			return -1, err
		}
		fd = next
	}
	return fd, nil
}

// Paths are fixed here, never supplied by the project or the tablet.
func readManifest(root int, path string) ([]byte, error) {
	if dir, leaf, nested := strings.Cut(path, "/"); nested {
		sub, err := unix.Openat(root, dir, dirFlags, 0)
		if err != nil {
			return nil, err
		}
		defer unix.Close(sub)
		root, path = sub, leaf
	}
	var st unix.Stat_t
	if err := unix.Fstatat(root, path, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Size > manifestLimit {
		return nil, errDenied
	}
	fd, err := unix.Openat(root, path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	var actual unix.Stat_t
	if unix.Fstat(fd, &actual) != nil || actual.Dev != st.Dev || actual.Ino != st.Ino ||
		actual.Mode&unix.S_IFMT != unix.S_IFREG || actual.Nlink != 1 || actual.Size > manifestLimit {
		return nil, errDenied
	}
	b, err := io.ReadAll(io.LimitReader(f, manifestLimit+1))
	if err != nil || len(b) > manifestLimit {
		return nil, errDenied
	}
	return b, nil
}

// Decode only object keys and activation flags. Reject duplicate keys so that
// another occurrence of the same key cannot override a disabled declaration.
func jsonFields(raw []byte) (map[string]json.RawMessage, bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	out := make(map[string]json.RawMessage)
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		var value json.RawMessage
		if err != nil || !ok || out[key] != nil || d.Decode(&value) != nil {
			return nil, false
		}
		out[key] = value
	}
	// The enclosing document was already checked with json.Valid.
	return out, true
}

func manifestNames(data []byte, section string) (map[string]bool, bool) {
	names := make(map[string]bool)
	if section == "mcp_servers" {
		var doc struct {
			Servers map[string]struct {
				Enabled  *bool `toml:"enabled"`
				Disabled bool  `toml:"disabled"`
			} `toml:"mcp_servers"`
		}
		if toml.Unmarshal(data, &doc) != nil {
			return nil, false
		}
		for id, s := range doc.Servers {
			names[id] = !s.Disabled && (s.Enabled == nil || *s.Enabled)
		}
		return names, true
	}
	if !json.Valid(data) {
		return nil, false
	}
	doc, ok := jsonFields(data)
	if !ok || doc[section] == nil {
		return names, ok
	}
	servers, ok := jsonFields(doc[section])
	if !ok {
		return nil, false
	}
	for id, raw := range servers {
		spec, ok := jsonFields(raw)
		if !ok {
			return nil, false
		}
		names[id] = (spec["enabled"] == nil || string(spec["enabled"]) == "true") &&
			(spec["disabled"] == nil || string(spec["disabled"]) == "false")
	}
	return names, true
}
