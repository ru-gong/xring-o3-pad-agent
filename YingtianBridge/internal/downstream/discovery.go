package downstream

import (
	"github.com/BurntSushi/toml"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
)

// Discover is a local, explicit, metadata-only operation. Do not expose its
// return value to Hermes. No commands, URLs, environment values, tool schemas
// or launcher arguments are exported or invoked here.
func Discover(home string) []map[string]string {
	found := []map[string]string{}
	if !filepath.IsAbs(home) {
		return found
	}
	fs, e := os.OpenRoot(home)
	if e != nil {
		return found
	}
	defer fs.Close()
	const config = ".codex/config.toml"
	if info, e := fs.Lstat(config); e == nil && info.Mode().IsRegular() && info.Size() <= 2<<20 {
		if f, e := fs.Open(config); e == nil {
			var doc struct {
				Servers map[string]struct {
					Command  string `toml:"command"`
					URL      string `toml:"url"`
					Enabled  *bool  `toml:"enabled"`
					Disabled bool   `toml:"disabled"`
				} `toml:"mcp_servers"`
			}
			_, e = toml.NewDecoder(io.LimitReader(f, 2<<20)).Decode(&doc)
			f.Close()
			if e == nil {
				for id, s := range doc.Servers {
					if !validName.MatchString(id) {
						continue
					}
					kind := "unknown"
					if s.Command != "" && s.URL == "" {
						kind = "stdio"
					} else if s.Command == "" && s.URL != "" {
						kind = "http"
					}
					found = append(found, map[string]string{"source": "codex", "id": id, "kind": kind, "enabled": strconv.FormatBool(!s.Disabled && (s.Enabled == nil || *s.Enabled))})
				}
			}
		}
	}
	for _, src := range []string{"antigravity", "antigravity-cli"} {
		p := filepath.Join(".gemini", src, "mcp")
		if info, err := fs.Stat(p); err != nil || !info.IsDir() {
			continue
		}
		dir, e := fs.Open(p)
		if e != nil {
			continue
		}
		entries, _ := dir.ReadDir(512)
		dir.Close()
		for _, item := range entries {
			if item.IsDir() && validName.MatchString(item.Name()) {
				found = append(found, map[string]string{"source": src, "id": item.Name(), "kind": "unknown", "enabled": "unknown"})
			}
		}
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i]["id"] == found[j]["id"] {
			return found[i]["source"] < found[j]["source"]
		}
		return found[i]["id"] < found[j]["id"]
	})
	return found
}
