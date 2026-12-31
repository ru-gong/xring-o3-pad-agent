package downstream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type httpWire struct {
	service          Service
	client           *http.Client
	version, session string
}

func openHTTP(s Service) (transport, error) {
	c, e := secureClient(s.CAPEM)
	if e != nil {
		return nil, e
	}
	return &httpWire{service: s, client: c}, nil
}
func (t *httpWire) protocol(v string) { t.version = v }
func (t *httpWire) headers(r *http.Request) {
	r.Header.Set("Accept", "application/json, text/event-stream")
	if t.service.Token != "" {
		r.Header.Set("Authorization", "Bearer "+t.service.Token)
	}
	if t.version != "" {
		r.Header.Set("MCP-Protocol-Version", t.version)
	}
	if t.session != "" {
		r.Header.Set("Mcp-Session-Id", t.session)
	}
}
func (t *httpWire) close() {
	defer t.client.CloseIdleConnections()
	if t.session == "" {
		return
	}
	// Only the session granted to our own initialize call.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	r, e := http.NewRequestWithContext(ctx, "DELETE", t.service.URL, nil)
	if e != nil {
		return
	}
	t.headers(r)
	if resp, e := t.client.Do(r); e == nil {
		resp.Body.Close()
	}
}

func (t *httpWire) do(ctx context.Context, q request) (json.RawMessage, error) {
	b, e := json.Marshal(q)
	if e != nil {
		return nil, errProtocol
	}
	req, e := http.NewRequestWithContext(ctx, "POST", t.service.URL, bytes.NewReader(b))
	if e != nil {
		return nil, errProtocol
	}
	// Never let a stale keep-alive connection trigger a second MCP POST.
	req.GetBody = nil
	t.headers(req)
	req.Header.Set("Content-Type", "application/json")
	resp, e := t.client.Do(req)
	if e != nil {
		return nil, errProtocol
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("MCP HTTP %d", resp.StatusCode)
	}
	if q.ID == 0 {
		// Consume bounded acknowledgements so the next POST can use this TLS connection.
		n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, maxMessage+1))
		if err != nil || n > maxMessage {
			return nil, errProtocol
		}
		return nil, nil
	}
	if id := resp.Header.Get("Mcp-Session-Id"); id != "" {
		if len(id) > 256 || strings.IndexFunc(id, func(r rune) bool { return r < 33 || r > 126 }) >= 0 || (q.Method != "initialize" && id != t.session) {
			return nil, errProtocol
		}
		t.session = id
	}
	contentType, _, e := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if e != nil {
		return nil, errProtocol
	}
	rd := io.LimitReader(resp.Body, maxMessage+1)
	switch contentType {
	case "application/json":
		b, e := io.ReadAll(rd)
		if e != nil || len(b) > maxMessage {
			return nil, errProtocol
		}
		result, e := response(b, q.ID)
		if e == nil && result == nil {
			return nil, errProtocol
		}
		return result, e
	case "text/event-stream":
		var data []string
		sc := bufio.NewScanner(rd)
		sc.Buffer(nil, maxMessage)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "data:") {
				data = append(data, strings.TrimPrefix(line[5:], " "))
			} else if line == "" && len(data) != 0 {
				raw := strings.Join(data, "\n")
				data = nil
				if strings.TrimSpace(raw) == "" {
					continue
				}
				out, e := response([]byte(raw), q.ID)
				if e != nil || out != nil {
					return out, e
				}
			}
		}
	}
	return nil, errProtocol
}

type stdioWire struct {
	cmd     *exec.Cmd
	dir     string
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	once    sync.Once
	pending atomic.Int64
	replies chan stdioReply
	stopped chan struct{}
	cleaned chan struct{}
}

type stdioReply struct {
	result json.RawMessage
	err    error
}

func openStdio(s Service, env wechatEnv) (*stdioWire, error) {
	dir, e := os.MkdirTemp("", "yingtian-mcp-*")
	if e != nil {
		return nil, errors.New("无法创建独立运行目录")
	}
	cmd, e := confined(s, dir, env)
	if e != nil {
		os.RemoveAll(dir)
		return nil, e
	}
	return startStdio(cmd, dir)
}

func startStdio(cmd *exec.Cmd, dir string) (*stdioWire, error) {
	success := false
	defer func() {
		if !success {
			os.RemoveAll(dir)
		}
	}()
	cmd.Dir = dir
	cmd.Env = append(cmd.Env, "HOME="+dir, "TMPDIR="+dir, "XDG_CONFIG_HOME="+dir, "XDG_CACHE_HOME="+dir, "XDG_DATA_HOME="+dir, "PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LANG=en_US.UTF-8", "PYTHONDONTWRITEBYTECODE=1", "PYTHONNOUSERSITE=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, e := cmd.StdinPipe()
	if e != nil {
		return nil, errProtocol
	}
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		stdin.Close()
		return nil, errProtocol
	}
	if cmd.Start() != nil {
		stdin.Close()
		stdout.Close()
		return nil, errors.New("无法启动独立 MCP 子进程")
	}
	t := &stdioWire{cmd: cmd, stdin: stdin, stdout: stdout, dir: dir,
		replies: make(chan stdioReply), stopped: make(chan struct{}), cleaned: make(chan struct{})}
	go t.readLoop()
	success = true
	return t, nil
}

func (t *stdioWire) terminate() {
	t.once.Do(func() {
		// Kill only our own private process group, never a process found by name.
		// The reader reaps the leader only after this kill, preventing PID reuse.
		close(t.stopped)
		_ = syscall.Kill(-t.cmd.Process.Pid, syscall.SIGKILL)
		t.stdin.Close()
		t.stdout.Close()
	})
}
func (t *stdioWire) protocol(string) {}
func (t *stdioWire) close() {
	t.terminate()
	<-t.cleaned
}
func (t *stdioWire) alive() bool {
	select {
	case <-t.stopped:
		return false
	default:
		return true
	}
}

// One reader owns stdout and Wait, including while idle. EOF, oversized
// frames and unsolicited responses retire the process without a new call.
func (t *stdioWire) readLoop() {
	defer func() {
		t.terminate()
		_ = t.cmd.Wait()
		os.RemoveAll(t.dir)
		close(t.cleaned)
	}()
	reader := bufio.NewScanner(t.stdout)
	reader.Buffer(nil, maxMessage)
	n := 0
	for reader.Scan() {
		n += len(reader.Bytes()) + 1
		if n > maxMessage {
			return
		}
		id := int(t.pending.Load())
		r, e := response(reader.Bytes(), id)
		if r == nil && e == nil {
			continue // informational notification
		}
		if id == 0 {
			return
		}
		t.pending.Store(0)
		select {
		case t.replies <- stdioReply{r, e}:
		case <-t.stopped:
			return
		}
		if e != nil {
			return
		}
		n = 0
	}
}

func (t *stdioWire) do(ctx context.Context, q request) (json.RawMessage, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	t.pending.Store(int64(q.ID))
	if json.NewEncoder(t.stdin).Encode(q) != nil {
		return nil, errProtocol
	}
	if q.ID == 0 {
		return nil, nil
	}
	select {
	case reply := <-t.replies:
		return reply.result, reply.err
	case <-t.stopped:
		return nil, errProtocol
	}
}
