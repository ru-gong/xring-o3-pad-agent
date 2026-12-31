package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const (
	MaxFile        = 128 << 10
	MaxLargeFile   = 2 << 20
	MaxReadLines   = 400
	MaxTreeLimit   = 500
	MaxDirEntries  = 50000
	MaxSearchLimit = 200
)

var denied = errors.New("目标未授权、文件类型不支持或超出范围")
var conflict = errors.New("文件版本已变化，请重新提案")

type Project struct {
	pinned      map[string]os.FileInfo
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Root        string   `json:"root"`
	Enabled     bool     `json:"enabled"`
	Dirs        []string `json:"dirs"`
	AllowWrite  bool     `json:"allowWrite"`
	AllowAgent  bool     `json:"allowAgent"`
	Services    []string `json:"services"`
	RulesFile   string   `json:"rulesFile"`
	DefaultMode string   `json:"defaultMode"`
}

func digest(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }
func checkPath(name string) bool {
	if name == "." {
		return true
	}
	if !filepath.IsLocal(name) || filepath.Clean(name) != name || len(name) > 1024 || strings.ContainsAny(name, "\\:") || strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 || !utf8.ValidString(name) {
		return false
	}
	for _, part := range strings.Split(strings.ToLower(name), "/") {
		// The bridge's own pairing bundles and app state are never project data.
		if strings.HasPrefix(part, "yingtianpad-") {
			return false
		}
		switch part {
		case "pad.json", "hermes_config.json", "state.enc", "settings.enc", "policy.enc", "pad_chat_token":
			return false
		}
		if strings.HasPrefix(part, ".") || strings.HasPrefix(part, "~") || strings.TrimSpace(part) != part || part == "node_modules" || part == "vendor" || part == "secrets" || part == "credentials" || part == "__pycache__" || part == "id_rsa" || part == "id_ed25519" || part == "keychains" {
			return false
		}
		for _, bad := range []string{".key", ".pem", ".p12", ".pfx", ".jks", ".keystore", ".sqlite", ".sqlite3", ".db", ".env", ".cer", ".crt", ".mobileprovision", ".token", ".kdbx", "credentials.json", "auth.json", "apikeys.json", "secrets.json", "passwords.txt", "config.toml", "config.yaml", "keychain-db"} {
			if strings.HasSuffix(part, bad) {
				return false
			}
		}
	}
	return true
}
func (p Project) allows(name string) bool {
	if !p.Enabled || !checkPath(name) {
		return false
	}
	for _, d := range p.Dirs {
		if d == "." || d == name || strings.HasPrefix(name, d+"/") {
			return true
		}
	}
	return false
}

// An empty filesystem grant is permitted only for an explicitly bound
// quick reader. Configure also verifies each actual service and rule.
func (p Project) toolsOnly() bool {
	return len(p.Dirs) == 0 && len(p.Services) > 0 && !p.AllowWrite && !p.AllowAgent && p.RulesFile == "" &&
		(p.DefaultMode == "" || p.DefaultMode == "auto" || p.DefaultMode == "B")
}
func (p Project) validate() error {
	if !validID(p.ID) || p.Name == "" || len(p.Name) > 200 || !filepath.IsAbs(p.Root) || p.Root == "/" || filepath.Clean(p.Root) != p.Root || (p.Enabled && len(p.Dirs) == 0 && !p.toolsOnly()) {
		return denied
	}
	if !p.Enabled {
		return nil
	}
	home, _ := os.UserHomeDir()
	for _, blocked := range []string{home, filepath.Join(home, "Documents"), filepath.Join(home, "Desktop"), filepath.Join(home, "Library"), "/Users", "/System", "/Library", "/private", "/Volumes"} {
		if strings.EqualFold(p.Root, blocked) {
			return denied
		}
	}
	if strings.HasPrefix(strings.ToLower(p.Root), strings.ToLower(filepath.Join(home, "Library"))+"/") {
		return denied
	}
	for _, part := range strings.Split(p.Root, "/") {
		if strings.HasPrefix(part, ".") || strings.HasPrefix(strings.ToLower(part), "yingtianpad-") {
			return denied
		}
	}
	for _, d := range p.Dirs {
		if !checkPath(d) {
			return denied
		}
		f, e := p.open(d, true)
		if e != nil {
			return denied
		}
		f.Close()
	}
	if p.RulesFile != "" && !p.allows(p.RulesFile) {
		return denied
	}
	return nil
}

// Bind authorized roots to their identities until the next local configuration.
func (p *Project) pinDirectories() error {
	p.pinned = map[string]os.FileInfo{}
	root, err := os.Lstat(p.Root)
	if err != nil || !root.IsDir() {
		return denied
	}
	p.pinned[p.Root] = root
	for _, d := range p.Dirs {
		f, err := p.open(d, true)
		if err != nil {
			return denied
		}
		info, err := f.Stat()
		f.Close()
		if err != nil {
			return denied
		}
		p.pinned[filepath.Join(p.Root, d)] = info
	}
	return nil
}
func (p Project) matchesDirectory(fd int, path string) bool {
	expected := p.pinned[path]
	if expected == nil {
		return true
	}
	var actual unix.Stat_t
	return unix.Fstat(fd, &actual) == nil && matchesPinned(expected, &actual)
}

func matchesPinned(expected os.FileInfo, actual *unix.Stat_t) bool {
	original, ok := expected.Sys().(*syscall.Stat_t)
	return ok && original.Ino == actual.Ino && original.Dev == actual.Dev
}

func regularProjectFile(st *unix.Stat_t) bool {
	return st.Mode&unix.S_IFMT == unix.S_IFREG && st.Nlink == 1 && st.Size >= 0 && st.Size <= MaxLargeFile
}

// Pin every path component, including the project root. Only regular, single-link
// files are visible. Never follow a symlink even when its destination is in scope.
func (p Project) open(rel string, dir bool) (*os.File, error) {
	if !p.allows(rel) {
		return nil, denied
	}
	root, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, denied
	}
	parts := strings.Split(strings.TrimPrefix(filepath.Join(p.Root, rel), "/"), "/")
	for i, part := range parts {
		flags := unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
		if i != len(parts)-1 || dir {
			flags |= unix.O_DIRECTORY
		}
		fd, e := unix.Openat(root, part, flags, 0)
		unix.Close(root)
		if e != nil {
			if i == len(parts)-1 && errors.Is(e, unix.ENOENT) {
				return nil, os.ErrNotExist
			}
			return nil, denied
		}
		if len(p.pinned) > 0 && !p.matchesDirectory(fd, "/"+strings.Join(parts[:i+1], "/")) {
			unix.Close(fd)
			return nil, denied
		}
		root = fd
	}
	f := os.NewFile(uintptr(root), rel)
	if !dir {
		var st unix.Stat_t
		if unix.Fstat(root, &st) != nil || !regularProjectFile(&st) {
			f.Close()
			return nil, denied
		}
	}
	return f, nil
}
func safeText(s string) bool {
	return validText([]byte(s), MaxFile)
}
func validText(b []byte, maxSize int) bool {
	return len(b) <= maxSize && utf8.Valid(b) && bytes.IndexByte(b, 0) < 0 && !bytes.Contains(b, []byte("PRIVATE KEY-----"))
}
func (p Project) readText(path string, maxSize int) ([]byte, error) {
	f, e := p.open(path, false)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	// Search and snapshots must still skip large files before reading them.
	// Keep the byte limit below as the file can grow after this check.
	if maxSize < MaxLargeFile {
		if info, err := f.Stat(); err != nil || info.Size() > int64(maxSize) {
			return nil, denied
		}
	}
	b, e := io.ReadAll(io.LimitReader(f, int64(maxSize)+1))
	if e != nil || !validText(b, maxSize) {
		return nil, denied
	}
	return b, nil
}
func (p Project) read(path string) (string, error) {
	b, err := p.readText(path, MaxFile)
	return string(b), err
}

func (p Project) readRange(path string, offset, limit int) (map[string]any, error) {
	if offset < 0 || limit < 0 || limit > MaxReadLines {
		return nil, errors.New("offset 不能为负数，limit 须在 1 至 400 之间")
	}
	if limit == 0 {
		limit = 200
	}
	b, err := p.readText(path, MaxLargeFile)
	if err != nil {
		return nil, denied
	}

	// Keep original line endings and count the entire file without allocating
	// a slice per line. Never skip or partially return an oversized line.
	var total, start, size int
	next, truncated := offset, false
	for line := range bytes.Lines(b) {
		total++
		switch {
		case total <= offset:
			start += len(line)
		case truncated || next-offset >= limit || size+len(line) > MaxFile:
			truncated = true
		default:
			size += len(line)
			next++
		}
	}
	return map[string]any{
		"path": path, "text": string(b[start : start+size]), "sha256": digest(b),
		"totalLines": total, "offset": offset, "nextOffset": next, "truncated": truncated,
	}, nil
}

func (p Project) snapshot(path string) (old, hash string, err error) {
	old, err = p.read(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", "missing", nil
	}
	if err != nil {
		return "", "", denied
	}
	return old, digest([]byte(old)), nil
}

type Entry struct {
	Path string `json:"path"`
	Dir  bool   `json:"dir,omitempty"`
	Line int    `json:"line,omitempty"`
	Text string `json:"text,omitempty"`
}

func (p Project) scanRoots(start string) ([]string, error) {
	if start == "" {
		start = "."
	}
	if p.allows(start) {
		return []string{start}, nil
	}
	if start != "." || !p.Enabled || len(p.Dirs) == 0 {
		return nil, denied
	}
	// A virtual root combines the grants without changing their configured order.
	roots := slices.Clone(p.Dirs)
	slices.SortFunc(roots, func(a, b string) int {
		return compareEntries(a, b, true, true)
	})
	return slices.Compact(roots), nil
}

func readDirEntries(f *os.File) ([]os.DirEntry, bool, error) {
	entries, err := f.ReadDir(MaxDirEntries + 1)
	if err != nil && err != io.EOF {
		return nil, false, denied
	}
	if len(entries) > MaxDirEntries {
		return entries[:MaxDirEntries], true, nil
	}
	return entries, false, nil
}

func isDraft(name string) bool {
	const prefix = "draft_"
	return len(name) >= len(prefix) && strings.EqualFold(name[:len(prefix)], prefix)
}

// For a virtual root, a grant can itself be inside a draft subtree.
func draftPath(path string) bool {
	for part := range strings.SplitSeq(path, "/") {
		if isDraft(part) {
			return true
		}
	}
	return false
}

func compareEntries(a, b string, aDir, bDir bool) int {
	if ad, bd := draftPath(a), draftPath(b); ad != bd {
		if ad {
			return 1
		}
		return -1
	}
	if aDir != bDir {
		if aDir {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

// Inspect names relative to the pinned directory. Opening each file from /
// would repeat every ancestor check for every item on every page.
func (p Project) appendTree(entries []Entry, dir string) ([]Entry, bool, error) {
	f, err := p.open(dir, true)
	if err != nil {
		return nil, false, denied
	}
	defer f.Close()
	ents, overflow, err := readDirEntries(f)
	if err != nil {
		return nil, false, err
	}
	entries = slices.Grow(entries, len(ents))
	fd := int(f.Fd())
	for _, ent := range ents {
		if ent.Type()&os.ModeSymlink != 0 {
			continue
		}
		path := filepath.Join(dir, ent.Name())
		if !p.allows(path) {
			continue
		}
		var st unix.Stat_t
		if unix.Fstatat(fd, ent.Name(), &st, unix.AT_SYMLINK_NOFOLLOW) != nil {
			continue
		}
		isDir := st.Mode&unix.S_IFMT == unix.S_IFDIR
		if !isDir && !regularProjectFile(&st) {
			continue
		}
		if pin := p.pinned[filepath.Join(p.Root, path)]; pin != nil && !matchesPinned(pin, &st) {
			continue
		}
		entries = append(entries, Entry{Path: path, Dir: isDir})
	}
	return entries, overflow, nil
}

func (p Project) tree(start string, offset, limit int) (map[string]any, error) {
	if offset < 0 {
		return nil, denied
	}
	if limit <= 0 {
		limit = 200
	}
	limit = min(limit, MaxTreeLimit)
	roots, err := p.scanRoots(start)
	if err != nil {
		return nil, err
	}
	entries := []Entry{}
	overflow := false
	for _, dir := range roots {
		var more bool
		entries, more, err = p.appendTree(entries, dir)
		if err != nil {
			return nil, err
		}
		overflow = overflow || more
	}
	slices.SortFunc(entries, func(a, b Entry) int {
		if len(roots) == 1 {
			return compareEntries(filepath.Base(a.Path), filepath.Base(b.Path), a.Dir, b.Dir)
		}
		return compareEntries(a.Path, b.Path, a.Dir, b.Dir)
	})
	total := len(entries)
	// Bound the start before adding the page size, even for offset == MaxInt.
	first := min(offset, total)
	page := slices.Clone(entries[first : first+min(limit, total-first)])
	next := offset + len(page)
	return map[string]any{
		"items": page, "total": total, "offset": offset,
		"nextOffset": next, "limited": overflow || next < total,
	}, nil
}

type searchEntry struct {
	parent string
	ent    os.DirEntry
	level  int
}

type fileSearch struct {
	project           Project
	visitedGrants     map[string]bool
	query             string
	skip, limit       int
	budget, bytesLeft int
	truncated         bool
	drafts            []searchEntry
	items             []Entry
}

func (p Project) search(start, query string, offset, limit int) (map[string]any, error) {
	if offset < 0 || len(query) > 256 || strings.TrimSpace(query) == "" {
		return nil, denied
	}
	if limit <= 0 {
		limit = 100
	}
	roots, err := p.scanRoots(start)
	if err != nil {
		return nil, err
	}
	s := fileSearch{
		project: p, query: strings.ToLower(query),
		skip: offset, limit: min(limit, MaxSearchLimit), items: []Entry{},
		budget: 12000, bytesLeft: 24 << 20,
	}
	if len(roots) > 1 {
		s.visitedGrants = make(map[string]bool, len(roots))
		for _, dir := range roots {
			s.visitedGrants[dir] = false
		}
	}
	// Defer draft subtrees across siblings and grants. Local sorting alone
	// would let a draft in the first directory exhaust the entire search.
	for _, dir := range roots {
		if s.done() {
			break
		}
		if err := s.walk(dir, 0); err != nil {
			return nil, err
		}
	}
	for len(s.drafts) > 0 && !s.done() {
		next := s.drafts[0]
		s.drafts = s.drafts[1:]
		s.visit(next)
	}
	return map[string]any{
		"items": s.items, "offset": offset, "nextOffset": offset + len(s.items),
		"limited": s.truncated || s.done(),
	}, nil
}

func (s *fileSearch) done() bool {
	return len(s.items) >= s.limit || s.budget <= 0 || s.bytesLeft <= 0
}

func (s *fileSearch) walk(dir string, level int) error {
	// Nested grants keep directory-first traversal order without duplicate hits.
	if s.visitedGrants[dir] {
		return nil
	}
	f, err := s.project.open(dir, true)
	if err != nil {
		return denied
	}
	ents, overflow, err := readDirEntries(f)
	f.Close()
	if err != nil {
		return err
	}
	if _, granted := s.visitedGrants[dir]; granted {
		s.visitedGrants[dir] = true
	}
	s.truncated = s.truncated || overflow
	// Sort before spending the traversal budget, even for wide directories.
	slices.SortFunc(ents, func(a, b os.DirEntry) int {
		return compareEntries(a.Name(), b.Name(), a.IsDir(), b.IsDir())
	})
	for _, ent := range ents {
		if s.done() {
			break
		}
		child := searchEntry{dir, ent, level + 1}
		if isDraft(ent.Name()) {
			// The remaining entries are all drafts. Bound pending work too.
			if len(s.drafts) >= s.budget {
				s.truncated = true
				break
			}
			s.drafts = append(s.drafts, child)
			continue
		}
		s.visit(child)
	}
	return nil
}

func (s *fileSearch) visit(child searchEntry) {
	s.budget--
	ent := child.ent
	if ent.Type()&os.ModeSymlink != 0 || !ent.IsDir() && !ent.Type().IsRegular() {
		return
	}
	path := filepath.Join(child.parent, ent.Name())
	if !s.project.allows(path) {
		return
	}
	if ent.IsDir() {
		if s.budget == 0 || child.level > 12 || s.walk(path, child.level) != nil {
			s.truncated = true
		}
		return
	}
	content, err := s.project.read(path)
	if err != nil {
		return
	}
	s.bytesLeft -= len(content)
	if s.bytesLeft < 0 {
		return
	}
	lineNo := 0
	for line := range strings.SplitSeq(content, "\n") {
		lineNo++
		if !strings.Contains(strings.ToLower(line), s.query) {
			continue
		}
		if s.skip > 0 {
			s.skip--
			continue
		}
		s.items = append(s.items, Entry{Path: path, Line: lineNo, Text: clip(line, 220)})
		if len(s.items) == s.limit {
			break
		}
	}
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) > n {
		return string([]rune(s)[:n]) + "…"
	}
	return s
}
func fileDiff(path, old, next string) string {
	var b bytes.Buffer
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", path, path)
	a, c := strings.Split(old, "\n"), strings.Split(next, "\n")
	i := 0
	for i < len(a) && i < len(c) && a[i] == c[i] {
		i++
	}
	x, y := len(a), len(c)
	for x > i && y > i && a[x-1] == c[y-1] {
		x--
		y--
	}
	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", i+1, x-i, i+1, y-i)
	for _, l := range a[i:x] {
		fmt.Fprintln(&b, "-"+l)
	}
	for _, l := range c[i:y] {
		fmt.Fprintln(&b, "+"+l)
	}
	return b.String()
}
func (p Project) writable(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	if !p.AllowWrite || !p.allows(path) || !p.allows(filepath.Dir(path)) || name == "agent.md" || name == "agents.md" || name == "skill.md" || name == "memory.md" || name == "当前交接.md" || strings.EqualFold(path, p.RulesFile) {
		return false
	}
	switch filepath.Ext(name) {
	case ".txt", ".md", ".csv", ".json", ".go", ".rs", ".py", ".swift", ".kt", ".ts", ".tsx", ".js", ".css", ".html", ".java", ".c", ".cpp", ".h":
		return true
	}
	return false
}

// sameEntry checks the name against a previously pinned descriptor without
// following links. A path or metadata change invalidates a pending commit.
func sameEntry(dir int, name string, st unix.Stat_t) bool {
	var current unix.Stat_t
	return unix.Fstatat(dir, name, &current, unix.AT_SYMLINK_NOFOLLOW) == nil &&
		current.Dev == st.Dev && current.Ino == st.Ino && current.Nlink == 1 &&
		current.Mode == st.Mode && current.Size == st.Size &&
		current.Mtim == st.Mtim && current.Ctim == st.Ctim
}

func sameHandle(a, b *os.File) bool {
	first, err := a.Stat()
	if err != nil {
		return false
	}
	second, err := b.Stat()
	return err == nil && os.SameFile(first, second)
}

func (p Project) apply(path, base, content string) error {
	if !p.writable(path) || !safeText(content) {
		return denied
	}
	dir := filepath.Dir(path)
	d, err := p.open(dir, true)
	if err != nil {
		return denied
	}
	defer d.Close()
	fd := int(d.Fd())
	name := filepath.Base(path)
	var original unix.Stat_t
	if base != "missing" {
		target, err := p.open(path, false)
		if err != nil {
			return conflict
		}
		defer target.Close()
		targetFD := int(target.Fd())
		if unix.Flock(targetFD, unix.LOCK_EX|unix.LOCK_NB) != nil {
			return conflict
		}
		if unix.Fstat(targetFD, &original) != nil || original.Mode&07111 != 0 || original.Uid != uint32(os.Geteuid()) || original.Mode&0200 == 0 || !sameEntry(fd, name, original) {
			return conflict
		}
		// On a case- or normalization-insensitive volume spelling is not identity.
		if p.RulesFile != "" {
			rule, err := p.open(p.RulesFile, false)
			if err != nil {
				return denied
			}
			isRule := sameHandle(target, rule)
			rule.Close()
			if isRule {
				return denied
			}
		}
		current, err := io.ReadAll(io.LimitReader(target, MaxFile+1))
		if err != nil || !safeText(string(current)) || digest(current) != base {
			return conflict
		}
	}
	tmp := ".yt-" + randID()
	n, err := unix.Openat(fd, tmp, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return denied
	}
	f := os.NewFile(uintptr(n), tmp)
	defer f.Close()
	// Never delete an unrelated name if the temporary directory entry is replaced.
	defer func() {
		var pinned, current unix.Stat_t
		if unix.Fstat(n, &pinned) == nil && unix.Fstatat(fd, tmp, &current, unix.AT_SYMLINK_NOFOLLOW) == nil && pinned.Dev == current.Dev && pinned.Ino == current.Ino {
			_ = unix.Unlinkat(fd, tmp, 0)
		}
	}()
	if _, err = f.WriteString(content); err != nil {
		return denied
	}
	if base != "missing" && unix.Fchmod(n, uint32(original.Mode)&0666) != nil {
		return denied
	}
	if err = f.Sync(); err != nil {
		return denied
	}
	var staged unix.Stat_t
	if unix.Fstat(n, &staged) != nil || staged.Size != int64(len(content)) {
		return conflict
	}
	// Reopen from the approved project path before consuming the pinned directory.
	check, err := p.open(dir, true)
	if err != nil {
		return conflict
	}
	defer check.Close()
	if !sameHandle(d, check) || !sameEntry(fd, tmp, staged) {
		return conflict
	}
	if base == "missing" {
		// linkat is an atomic create-if-absent. A competing creator is never replaced.
		if unix.Linkat(fd, tmp, fd, name, 0) != nil {
			return conflict
		}
		if unix.Unlinkat(fd, tmp, 0) != nil {
			return errors.New("新文件已创建，临时链接清理未确认")
		}
	} else {
		// Advisory flock protects cooperating writers. External editors that ignore
		// locks can still race the last check and rename; POSIX has no hash CAS.
		if !sameEntry(fd, name, original) || unix.Renameat(fd, tmp, fd, name) != nil {
			return conflict
		}
	}
	if err = d.Sync(); err != nil {
		return errors.New("目标目录同步未确认")
	}
	result, err := p.open(path, false)
	if err != nil {
		return errors.New("写入后对象校验失败")
	}
	defer result.Close()
	buf, err := io.ReadAll(io.LimitReader(result, MaxFile+1))
	if err != nil || !sameHandle(result, f) || string(buf) != content {
		return errors.New("写入后核验失败")
	}
	return nil
}
