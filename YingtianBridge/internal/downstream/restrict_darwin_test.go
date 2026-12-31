//go:build darwin

package downstream

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSubprocessSandboxChild(t *testing.T) {
	if len(os.Args) < 5 || os.Args[len(os.Args)-3] != "--confined-fixture" {
		return
	}
	outside := os.Args[len(os.Args)-2]
	addr := os.Args[len(os.Args)-1]
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "cache"), []byte("temporary"), 0600); err != nil {
		os.Exit(42)
	}
	if err := os.WriteFile(outside, []byte("not allowed"), 0600); !errors.Is(err, os.ErrPermission) {
		os.Exit(43)
	}
	if c, e := net.DialTimeout("tcp", addr, time.Second); e == nil {
		c.Close()
		os.Exit(44)
	}
	if filepath.Base(os.Getenv("WECHAT_CODEX_AUDIT")) == "read.jsonl" {
		if os.Getenv("WECHAT_CLI_STRICT_READ_ONLY") != "1" {
			os.Exit(45)
		}
		if os.WriteFile(os.Getenv("WECHAT_CODEX_AUDIT"), []byte("simulation"), 0600) != nil {
			os.Exit(46)
		}
	}
	// The parent will collect the fixture, then only our private process
	// group will be terminated.
	enc := json.NewEncoder(os.Stdout)
	dec := json.NewDecoder(os.Stdin)
	for {
		var r struct {
			ID     int
			Method string
		}
		if dec.Decode(&r) != nil {
			os.Exit(0)
		}
		if r.ID == 0 {
			continue
		}
		result := map[string]any{"tools": []any{}}
		if r.Method == "initialize" {
			result = map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{"tools": struct{}{}}}
		}
		enc.Encode(map[string]any{"jsonrpc": "2.0", "id": r.ID, "result": result})
	}
}

func TestMacStdioSandbox(t *testing.T) {
	ln, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	home, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("HOME", home)
	cfg, e := os.UserConfigDir()
	if e != nil || !strings.HasPrefix(cfg, home+"/") {
		t.Fatal("not a test profile")
	}
	if e = os.MkdirAll(cfg, 0700); e != nil {
		t.Fatal(e)
	}
	outside := filepath.Join(home, "outside")
	for _, id := range []string{"lab", "local-wechat-readonly"} {
		s := Service{ID: id, Kind: "stdio", Command: exe, Args: []string{"-test.run=TestSubprocessSandboxChild", "--", "--confined-fixture", outside, ln.Addr().String()}}
		m := New()
		t.Cleanup(m.Reset)
		if _, e = m.Tools(context.Background(), s); e != nil {
			t.Fatalf("%s did not pass subprocess checks: %v", id, e)
		}
		if _, e = os.Stat(outside); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("outside write")
		}
	}
	log, e := wechatAudit()
	if e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile(log)
	if e != nil || string(data) != "simulation" {
		t.Fatal("isolated audit failed")
	}
	if e = os.Remove(log); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(outside, log); e != nil {
		t.Fatal(e)
	}
	if _, e = wechatAudit(); e == nil {
		t.Fatal("accepted audit file symlink")
	}
}
