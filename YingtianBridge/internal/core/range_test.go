package core

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestReadRangePaging(t *testing.T) {
	p := fixtureProject(t)
	const path = "docs/分页.txt"
	line := strings.Repeat("x", MaxFile-1) + "\n"
	for _, tc := range []struct {
		name, content string
		offset, limit int
		want          string
		total, next   int
		truncated     bool
	}{
		{"empty", "", 0, 1, "", 0, 0, false},
		{"crlf", "一\r\n\n三", 0, 2, "一\r\n\n", 3, 2, true},
		{"last", "一\r\n\n三", 2, 1, "三", 3, 3, false},
		{"eof", "一\n", 1, 1, "", 1, 1, false},
		{"past eof", "一\n", math.MaxInt, 400, "", 1, math.MaxInt, false},
		{"default", strings.Repeat("a\n", 202), 1, 0, strings.Repeat("a\n", 200), 202, 201, true},
		{"max lines", strings.Repeat("\n", 401), 0, 400, strings.Repeat("\n", 400), 401, 400, true},
		{"byte cap", line + "二\n", 0, 2, line, 2, 1, true},
		{"no split", "一\n" + line + "三\n", 0, 3, "一\n", 3, 1, true},
		{"oversize line", "x" + line + "三\n", 0, 2, "", 2, 0, true},
		{"large file", strings.Repeat(line, MaxLargeFile/MaxFile), 15, 2, line, 16, 16, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixtureWrite(t, p, path, tc.content)
			got, err := p.readRange(path, tc.offset, tc.limit)
			if err != nil {
				t.Fatal(err)
			}
			if got["path"] != path || got["sha256"] != digest([]byte(tc.content)) || got["text"] != tc.want ||
				got["offset"] != tc.offset || got["nextOffset"] != tc.next || got["totalLines"] != tc.total ||
				got["truncated"] != tc.truncated {
				t.Fatalf("unexpected page %#.160v", got)
			}
			if len(tc.content) > MaxFile {
				if _, _, err := p.snapshot(path); err == nil {
					t.Fatal("oversize file exposed through snapshot")
				}
			}
		})
	}
}

func TestReadRangeRejectsUnsafeInput(t *testing.T) {
	p := fixtureProject(t)
	const path = "docs/valid.txt"
	fixtureWrite(t, p, path, "ok\n")
	for _, args := range [][2]int{{-1, 1}, {0, -1}, {0, 401}} {
		if _, err := p.readRange(path, args[0], args[1]); err == nil {
			t.Errorf("accepted invalid range %v", args)
		}
	}
	for _, tail := range []string{"\x00", "\xff", "PRIVATE KEY-----", strings.Repeat("x", MaxLargeFile-2)} {
		fixtureWrite(t, p, path, "ok\n"+tail)
		if _, err := p.readRange(path, 0, 1); err == nil {
			t.Errorf("accepted unsafe or oversized unrequested suffix %.20q", tail)
		}
	}
	target := filepath.Join(p.Root, "outside.txt")
	fixtureWrite(t, p, "outside.txt", "restricted")
	if err := os.Symlink(target, filepath.Join(p.Root, "docs/link.txt")); err != nil {
		t.Fatal(err)
	}
	fixtureWrite(t, p, path, "single\n")
	if err := os.Link(filepath.Join(p.Root, path), filepath.Join(p.Root, "docs/hard.txt")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(p.Root, "docs/pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"docs/link.txt", "docs/hard.txt", "docs/pipe", "docs", "outside.txt", "docs/../outside.txt", "docs/missing.txt"} {
		if _, err := p.readRange(name, 0, 1); err != denied {
			t.Errorf("expected denial for %q, got %v", name, err)
		}
	}
}
