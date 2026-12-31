package core

// This restricted Git view compares the worktree to the staged index. It
// deliberately never invokes git, reads gitconfig, follows .git files, searches
// untracked paths, runs filters, refreshes the index or writes lock files.

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1" // Git object identity, not an authorization digest.
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	gitIndexLimit    = 16 << 20
	gitIndexEntries  = 150000
	gitObjectLimit   = MaxFile + 4096
	gitPackScanLimit = 8
)

var gitUnsupported = errors.New("仅支持项目根下标准 .git 目录和完整的 SHA-1 v2/v3 索引，索引缺失、异常或超限")
var gitBlobUnavailable = errors.New("暂存区原文不可安全读取，仅支持 128 KiB 内的文本及本地完整 Git 对象")

// metaFile takes internal literals and generated hex components only. Select
// .git/index or a Git object without following any symlink (even in Root).
func (p Project) metaFile(name string, dir bool) (*os.File, error) {
	if !p.Enabled || !filepath.IsAbs(p.Root) || p.Root == "/" || filepath.Clean(p.Root) != p.Root || !filepath.IsLocal(name) || filepath.Clean(name) != name {
		return nil, denied
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, denied
	}
	parts := strings.Split(strings.TrimPrefix(filepath.Join(p.Root, ".git", name), "/"), "/")
	for i, part := range parts {
		flags := unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
		if i < len(parts)-1 || dir {
			flags |= unix.O_DIRECTORY
		}
		next, err := unix.Openat(fd, part, flags, 0)
		unix.Close(fd)
		if err != nil {
			return nil, denied
		}
		if len(p.pinned) > 0 && !p.matchesDirectory(next, "/"+strings.Join(parts[:i+1], "/")) {
			unix.Close(next)
			return nil, denied
		}
		fd = next
	}
	if !dir {
		var st unix.Stat_t
		if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
			unix.Close(fd)
			return nil, denied
		}
	}
	return os.NewFile(uintptr(fd), name), nil
}

func (p Project) gitMetadata(name string) ([]byte, error) {
	f, err := p.metaFile(name, false)
	if err != nil {
		return nil, gitUnsupported
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, gitIndexLimit+1))
	if err != nil || len(buf) > gitIndexLimit || len(buf) < sha1.Size {
		return nil, gitUnsupported
	}
	sum := sha1.Sum(buf[:len(buf)-sha1.Size])
	if !bytes.Equal(sum[:], buf[len(buf)-sha1.Size:]) {
		return nil, gitUnsupported
	}
	return buf[:len(buf)-sha1.Size], nil
}

type gitEntry struct {
	path     string
	oid      [sha1.Size]byte
	conflict bool
}

func (p Project) trackedPaths(only string) ([]gitEntry, error) {
	buf, err := p.gitMetadata("index")
	if err != nil || len(buf) < 12 || string(buf[:4]) != "DIRC" {
		return nil, gitUnsupported
	}
	order := binary.BigEndian
	version := order.Uint32(buf[4:])
	count := order.Uint32(buf[8:])
	if version != 2 && version != 3 || count > gitIndexEntries {
		return nil, gitUnsupported
	}
	buf = buf[12:]
	var entries []gitEntry
	for range count {
		if len(buf) < 64 {
			return nil, gitUnsupported
		}
		entry := buf
		mode, flags := order.Uint32(entry[24:]), order.Uint16(entry[60:])
		off := 62
		var extra uint16
		if flags&0x4000 != 0 {
			if version != 3 {
				return nil, gitUnsupported
			}
			extra = order.Uint16(entry[62:])
			off += 2
		}
		length := bytes.IndexByte(entry[off:], 0)
		if length <= 0 || min(length, 0xfff) != int(flags&0xfff) {
			return nil, gitUnsupported
		}
		size := (off + length + 1 + 7) &^ 7
		if size > len(entry) {
			return nil, gitUnsupported
		}
		buf = buf[size:]
		// Don't open submodules, symlinks, sparse/skipped or intent-to-add entries.
		if mode&0170000 != 0100000 || extra&0x6000 != 0 {
			continue
		}
		path := string(entry[off : off+length])
		if only != "" && path != only || path == "." || !p.allows(path) {
			continue
		}
		if len(entries) > 0 && entries[len(entries)-1].path == path {
			entries[len(entries)-1].conflict = true
			continue
		}
		entries = append(entries, gitEntry{path: path, oid: [20]byte(entry[40:60]), conflict: flags&0x3000 != 0})
	}
	// Mandatory extensions such as split/sparse index change path semantics.
	for len(buf) > 0 {
		if len(buf) < 8 || buf[0] < 'A' || buf[0] > 'Z' {
			return nil, gitUnsupported
		}
		n := int(order.Uint32(buf[4:]))
		if n > len(buf)-8 {
			return nil, gitUnsupported
		}
		buf = buf[8+n:]
	}
	return entries, nil
}

func gitBlobHash(s string) [20]byte {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d%c", len(s), 0)
	io.WriteString(h, s)
	return [20]byte(h.Sum(nil))
}

func (p Project) gitStatus() (any, error) {
	if !p.Enabled {
		return nil, denied
	}
	entries, err := p.trackedPaths("")
	if err != nil {
		return nil, err
	}
	items := []map[string]string{}
	remaining := 8 << 20
	limited := false
	skipped := 0
	for i, e := range entries {
		if i >= 1600 || remaining <= 0 || len(items) >= 100 {
			limited = true
			break
		}
		text, err := p.read(e.path)
		remaining -= len(text)
		status := ""
		switch {
		case err != nil && !errors.Is(err, os.ErrNotExist):
			skipped++
			continue
		case e.conflict:
			status = "conflict"
		case errors.Is(err, os.ErrNotExist):
			status = "deleted"
		case gitBlobHash(text) != e.oid:
			status = "modified"
		default:
			continue
		}
		items = append(items, map[string]string{"path": e.path, "status": status})
	}
	return map[string]any{"basis": "worktree-vs-index", "scope": "仅授权范围内已跟踪文本的字节变化，不含未跟踪、暂存区对 HEAD 或权限变化", "items": items, "limited": limited, "skipped": skipped}, nil
}

// Defend against decompression bombs and object substitution. A blob is
// returned only if its declared size, contents, type and object ID all match.
func gitInflate(r io.Reader) ([]byte, error) {
	zr, err := zlib.NewReader(r)
	if err != nil {
		return nil, gitBlobUnavailable
	}
	defer zr.Close()
	buf, err := io.ReadAll(io.LimitReader(zr, MaxFile+64))
	if err != nil || len(buf) > MaxFile+32 {
		return nil, gitBlobUnavailable
	}
	return buf, nil
}

func (p Project) stagedText(e gitEntry) (string, error) {
	hash := hex.EncodeToString(e.oid[:])
	f, err := p.metaFile("objects/"+hash[:2]+"/"+hash[2:], false)
	var value string
	if err == nil {
		defer f.Close()
		data, err := gitInflate(io.LimitReader(f, gitObjectLimit))
		if err != nil {
			return "", gitBlobUnavailable
		}
		prefix, body, ok := bytes.Cut(data, []byte{0})
		if !ok || string(prefix) != fmt.Sprintf("blob %d", len(body)) {
			return "", gitBlobUnavailable
		}
		value = string(body)
	} else {
		value, err = p.gitPackedBlob(e.oid)
		if err != nil {
			return "", gitBlobUnavailable
		}
	}
	if !safeText(value) || gitBlobHash(value) != e.oid {
		return "", gitBlobUnavailable
	}
	return value, nil
}

func (p Project) gitDiff(path string) (any, error) {
	if path == "." || !p.allows(path) {
		return nil, denied
	}
	entries, err := p.trackedPaths(path)
	if err != nil {
		return nil, err
	}
	if len(entries) != 1 || entries[0].conflict {
		return nil, denied
	}
	e := entries[0]
	text, err := p.read(path)
	deleted := errors.Is(err, os.ErrNotExist)
	if err != nil && !deleted {
		return nil, denied
	}
	diff := ""
	if deleted || gitBlobHash(text) != e.oid {
		old, err := p.stagedText(e)
		if err != nil {
			return nil, err
		}
		diff = fileDiff(path, old, text)
		if len(diff) > MaxFile {
			return nil, gitBlobUnavailable
		}
	}
	return map[string]any{"basis": "worktree-vs-index", "path": path, "diff": diff, "deleted": deleted}, nil
}

// Bounded v2 pack index lookup. Never resolve deltas against another path,
// fetch missing objects, consult alternates, or open arbitrary pack names.
func (p Project) gitPackedBlob(id [20]byte) (string, error) {
	dir, err := p.metaFile("objects/pack", true)
	if err != nil {
		return "", gitBlobUnavailable
	}
	defer dir.Close()
	names, _ := dir.Readdirnames(128)
	count := 0
	for _, name := range names {
		if len(name) != 49 || !strings.HasPrefix(name, "pack-") || !strings.HasSuffix(name, ".idx") {
			continue
		}
		if _, err := hex.DecodeString(name[5:45]); err != nil {
			continue
		}
		count++
		if count > gitPackScanLimit {
			break
		}
		buf, err := p.gitMetadata("objects/pack/" + name)
		if err != nil || len(buf) < 1032+20 || !bytes.Equal(buf[:8], []byte{255, 116, 79, 99, 0, 0, 0, 2}) {
			continue
		}
		n := int(binary.BigEndian.Uint32(buf[1028:]))
		if n <= 0 || n > (len(buf)-1032-20)/28 {
			continue
		}
		// The fanout table bounds the object-ID search; <= 16 MiB per index.
		keys := buf[1032 : 1032+n*20]
		left, right := 0, n
		for left < right {
			mid := (left + right) / 2
			if bytes.Compare(keys[mid*20:(mid+1)*20], id[:]) < 0 {
				left = mid + 1
			} else {
				right = mid
			}
		}
		if left >= n || !bytes.Equal(keys[left*20:(left+1)*20], id[:]) {
			continue
		}
		off := binary.BigEndian.Uint32(buf[1032+24*n+4*left:])
		if off < 12 || off >= 0x80000000 {
			return "", gitBlobUnavailable
		}
		pack, err := p.metaFile("objects/pack/"+strings.TrimSuffix(name, ".idx")+".pack", false)
		if err != nil {
			return "", gitBlobUnavailable
		}
		defer pack.Close()
		var header [12]byte
		if _, err = pack.ReadAt(header[:], 0); err != nil || string(header[:4]) != "PACK" || !slices.Contains([]uint32{2, 3}, binary.BigEndian.Uint32(header[4:])) || int(binary.BigEndian.Uint32(header[8:])) != n {
			return "", gitBlobUnavailable
		}
		r := io.NewSectionReader(pack, int64(off), gitObjectLimit)
		var code [1]byte
		if _, err = io.ReadFull(r, code[:]); err != nil || (code[0]>>4)&7 != 3 {
			return "", gitBlobUnavailable
		}
		size := int(code[0] & 15)
		for shift := 4; code[0]&128 != 0; shift += 7 {
			if shift > 18 {
				return "", gitBlobUnavailable
			}
			if _, err = io.ReadFull(r, code[:]); err != nil {
				return "", gitBlobUnavailable
			}
			size += int(code[0]&127) << shift
		}
		if size > MaxFile {
			return "", gitBlobUnavailable
		}
		body, err := gitInflate(r)
		if err != nil || len(body) != size {
			return "", gitBlobUnavailable
		}
		return string(body), nil
	}
	return "", gitBlobUnavailable
}
