//go:build darwin

package downstream

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// The executable and arguments are trusted local settings, never MCP input.
// Pass filesystem paths as parameters, not interpolated Seatbelt code.
// Fail closed on an absent helper, rejected profile, or untrusted audit path.
func confined(s Service, dir string, env wechatEnv) (*exec.Cmd, error) {
	const helper = "/usr/bin/sandbox-exec"
	fi, e := os.Stat(helper)
	if e != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0111 == 0 {
		return nil, errDenied
	}
	canonical, e := filepath.EvalSymlinks(dir)
	if e != nil {
		return nil, errDenied
	}
	args := []string{"-D", "WORK=" + canonical}
	profile := `(version 1)
(allow default)
(deny network* (with no-log))
(deny file-write* (with no-log))
(deny appleevent-send)
(deny mach-register)
(deny signal (target others))
(allow file-write* (subpath (param "WORK")) (literal "/dev/null"))
`
	if s.profile() == "wechat" {
		if env.audit == "" || (strings.HasPrefix(s.ID, "wechat-quick-") && len(env.quick) == 0) {
			return nil, errDenied
		}
		args = append(args, "-D", "AUDIT="+filepath.Dir(env.audit))
		profile += `(allow file-write* (subpath (param "AUDIT")))`
	}
	args = append(args, "-p", profile, s.Command)
	cmd := exec.Command(helper, append(args, s.Args...)...)
	if env.audit != "" {
		cmd.Env = []string{"WECHAT_CLI_STRICT_READ_ONLY=1", "WECHAT_CODEX_AUDIT=" + env.audit}
		cmd.Env = append(cmd.Env, env.quick...)
	}
	return cmd, nil
}

// Ensure the sole persistent write exception is an owned, private, dedicated
// audit folder. Reject folder aliases and non-regular preexisting audit logs.
func wechatAudit() (string, error) {
	app, e := os.UserConfigDir()
	if e != nil || !filepath.IsAbs(app) {
		return "", errDenied
	}
	app, e = filepath.EvalSymlinks(app)
	if e != nil {
		return "", errDenied
	}
	root, e := os.OpenRoot(app)
	if e != nil {
		return "", errDenied
	}
	defer root.Close()
	rel := ""
	for _, name := range []string{"YingtianBridge", "Audit", "Wechat", "read.jsonl"} {
		rel = filepath.Join(rel, name)
		log := name == "read.jsonl"
		if !log {
			if e := root.Mkdir(rel, 0700); e != nil && !os.IsExist(e) {
				return "", errDenied
			}
		}
		info, e := root.Lstat(rel)
		if log && os.IsNotExist(e) {
			break
		}
		if e != nil || (!log && !info.IsDir()) || (log && !info.Mode().IsRegular()) || info.Mode().Perm()&0022 != 0 {
			return "", errDenied
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || uint64(st.Uid) != uint64(os.Getuid()) || (log && st.Nlink != 1) {
			return "", errDenied
		}
	}
	return filepath.Join(app, rel), nil
}
