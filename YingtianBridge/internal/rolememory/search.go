package rolememory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/lib/pq"
	"golang.org/x/sys/unix"
)

const socketDir = "/tmp"

// Do not call pq.NewConfig, sql.Open or pq.NewConnector with the configured
// DSN. They can inherit PGSERVICE, PGOPTIONS, host lists, credentials, etc.
// The OS user's local socket is the only allowed backend. No fallback.
func localDB(database, dir string) (*sql.DB, error) {
	var st unix.Stat_t
	account, e := user.Current()
	if e != nil || os.Getenv("PQGO_DEBUG") != "" ||
		unix.Lstat(filepath.Join(dir, ".s.PGSQL.5432"), &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFSOCK || int(st.Uid) != os.Geteuid() {
		return nil, denied
	}
	connector, e := pq.NewConnectorConfig(pq.Config{
		Host: dir, Port: 5432, Database: database, User: account.Username, Passfile: os.DevNull + "/.pgpass",
		SSLMode: pq.SSLModeDisable, ClientEncoding: "UTF8", Datestyle: "ISO, MDY",
		ConnectTimeout: 2 * time.Second, ApplicationName: "YingtianBridgeReadOnly",
		Runtime: map[string]string{"search_path": "pg_catalog", "default_transaction_read_only": "on", "statement_timeout": "5000", "lock_timeout": "400", "idle_in_transaction_session_timeout": "5000"},
	})
	if e != nil {
		return nil, denied
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(0)
	return db, nil
}

const roleGranted = `
SELECT EXISTS (
  SELECT 1
  FROM agent_memory.agents a
  JOIN agent_memory.namespace_grants g
    ON g.agent_id=a.agent_id AND g.namespace=a.primary_namespace AND g.permission='read'
  WHERE a.enabled AND a.semantic_memory_enabled
    AND a.agent_id=$1 AND a.primary_namespace=$2
    AND EXISTS (SELECT 1 FROM agent_memory.threads t
                WHERE t.agent_id=a.agent_id AND t.is_current AND t.status='active')
    AND current_database()=$3 AND inet_server_addr() IS NULL
    AND current_setting('transaction_read_only')='on'
    AND current_setting('search_path')='pg_catalog'
)`

// Parameterized literal keyword search only. Both current registry membership
// and the stored grant must agree. Never resolve a session or an arbitrary
// source, including another owner's grant in a shared namespace.
const lookup = `
WITH corpus(kind,identifier,title,body,state,observed,locator) AS (
 SELECT 'memory',m.record_id,m.title,m.content,m.status,m.updated_at,
        CASE WHEN m.source_locator ~ '^(codex://thread|antigravity://(desktop|conversation))/[a-zA-Z0-9_-]+/candidate$'
             THEN coalesce(m.metadata->>'source_path','') ELSE m.source_locator END
 FROM agent_memory.memory_records m
 WHERE m.owner_agent_id=$1 AND m.namespace=$2
   AND m.classification=ANY($3::text[]) AND m.status IN ('active','confirmed')
   AND coalesce(m.metadata->>'source_kind','')<>'historical_chat_episode'
   AND coalesce(m.metadata->>'submitted_by',m.owner_agent_id)=m.owner_agent_id
   AND m.memory_type IN ('fact','decision','correction','task','risk','preference','source_summary')
   AND (m.effective_from IS NULL OR m.effective_from<=now())
   AND (m.effective_to IS NULL OR m.effective_to>now())
 UNION ALL
 SELECT 'document',c.chunk_id,d.title,c.content,v.status,v.source_modified_at,d.source_locator
 FROM agent_memory.sources s
 JOIN agent_memory.source_grants g ON g.source_id=s.source_id AND g.agent_id=$1 AND g.permission='read'
 JOIN agent_memory.documents d ON d.source_id=s.source_id
 JOIN agent_memory.document_versions v ON v.document_id=d.document_id
 JOIN agent_memory.chunks c ON c.version_id=v.version_id
 WHERE s.owner_agent_id=$1 AND s.namespace=$2 AND s.enabled
   -- The source ingester omits semantic_index. Registry sync writes it.
   -- Require an active, indexed source in YAML for either representation.
   AND (NOT (s.config ? 'semantic_index') OR s.config->'semantic_index'='true'::jsonb)
   AND s.config->>'ingestion'='document' AND s.source_type<>'codex_thread_history'
   AND ($4::jsonb->>s.source_id)=s.classification
   AND v.status='active' AND v.source_modified_at IS NOT NULL
)
SELECT kind,identifier::text,title,body,state,observed,locator
FROM corpus
WHERE length(title)<=512 AND length(body)<=16384 AND length(locator)<=4096
  AND NOT EXISTS (
    SELECT 1 FROM unnest($5::text[]) term
    WHERE strpos(lower(title || ' ' || body),lower(term))=0
  )
ORDER BY observed DESC, identifier
LIMIT $6`

type hit struct {
	Source    string `json:"source"`
	Reference string `json:"reference"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Observed  string `json:"observed"`
	Excerpt   string `json:"excerpt"`
	Stale     bool   `json:"stale,omitempty"`
}

// Check the complete indexed title and body before redaction or clipping.
// A credential or conversation marker disqualifies the entire row.
var (
	hardSecretText = regexp.MustCompile(`(?i)-----BEGIN [^-]*PRIVATE KEY|postgres(?:ql)?://|` +
		`(?:api[ _-]?key|client[ _-]?secret|(?:access|refresh)[ _-]?token|token|secret|password|private[ _-]?key|authorization|cookie|session[ _-]?id|thread[ _-]?id|密码|私钥|密钥)[ '"\t]*[:=：]|` +
		`bearer\s+\S+|sk-[a-z0-9_-]{16,}|Agent\s+最终回答：|historical_chat_episode|用户请求：`)
	redactableText = regexp.MustCompile(`(?i)(?:(?:codex|antigravity|file)://|/(?:Users|home|private|var|tmp|opt|Volumes)/|~/)[^\s<>"']*|` +
		`[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}`)
)

func visible(home, kind, path string, stamp time.Time) (visible, stale bool) {
	path, e := url.PathUnescape(path)
	if e != nil {
		return false, false
	}
	path = strings.ReplaceAll(path, "\\", "/")
	base := strings.ToLower(filepath.Base(path))
	if base == "agent.md" || base == "agents.md" || strings.Contains(path, "://") || strings.Contains("/"+path+"/", "/内部交互/飞书工作台快照/") {
		return false, false
	}
	for _, marker := range []string{"凭据", "密码", "密钥", "私钥", "未公开专利", "原始录音", "未经确认", "未确认转写", "/.codex/", "/.gemini/", "/sessions/"} {
		if strings.Contains(path, marker) {
			return false, false
		}
	}
	if strings.Contains("/"+path, "/.") {
		return false, false
	}
	if kind == "memory" {
		return true, false
	}
	// A timestamp mismatch only qualifies the indexed excerpt. Never open
	// the document or follow a replacement link to fetch its contents.
	if kind != "document" || !strings.HasPrefix(path, home+"/") || filepath.Clean(path) != path {
		return false, false
	}
	exact, e := filepath.EvalSymlinks(path)
	if e != nil || exact != path {
		return false, false
	}
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() {
		return false, false
	}
	return true, info.ModTime().Sub(stamp).Abs() >= 2*time.Microsecond
}

func snippet(body, first string) string {
	body = redactableText.ReplaceAllString(body, "[隐去]")
	text := []rune(strings.Join(strings.Fields(body), " "))
	if len(text) <= 320 {
		return string(text)
	}
	start := 0
	if _, after, ok := strings.Cut(strings.ToLower(string(text)), strings.ToLower(first)); ok {
		start = max(0, min(len(text)-320, len(text)-utf8.RuneCountInString(after)-utf8.RuneCountInString(first)-96))
	}
	return string(text[start : start+320])
}

type candidate struct {
	source, identifier, title, body, status, path string
	stamp                                         time.Time
}

type searchResult struct {
	hits          []hit
	filteredCount int
	staleCount    int
}

// Project an indexed candidate into the fields permitted to leave the Mac.
func (result *searchResult) add(c candidate, home, pin, first string) {
	if hardSecretText.MatchString(c.title + "\n" + c.body) {
		result.filteredCount++
		return
	}
	ok, stale := visible(home, c.source, c.path, c.stamp)
	if !ok {
		result.filteredCount++
		return
	}
	if stale {
		result.staleCount++
	}
	title := []rune(strings.Join(strings.Fields(redactableText.ReplaceAllString(c.title, "[隐去]")), " "))
	result.hits = append(result.hits, hit{
		Source: c.source, Status: c.status, Stale: stale,
		Reference: fmt.Sprintf("%x", sha256.Sum256([]byte(pin+c.identifier)))[:16],
		Observed:  c.stamp.UTC().Format(time.RFC3339),
		Title:     string(title[:min(96, len(title))]),
		Excerpt:   snippet(c.body, first),
	})
}

func (result *searchResult) response() map[string]any {
	notice := "仅本岗位已生效记忆及已索引文档的关键词片段。未检索候选、原对话或共享资料，按时间核对原始证据。"
	if result.staleCount > 0 {
		notice += fmt.Sprintf("有 %d 条文档的索引可能已过期。", result.staleCount)
	}
	if result.filteredCount > 0 {
		notice += fmt.Sprintf("已过滤 %d 条敏感或路径不安全的记录。", result.filteredCount)
	}
	return map[string]any{
		"source": "indexed_role_memory", "results": result.hits, "notice": notice,
		"filteredCount": result.filteredCount, "staleCount": result.staleCount,
	}
}

func run(ctx context.Context, db *sql.DB, home string, s scope, terms []string, limit int) (*searchResult, error) {
	tx, e := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var granted bool
	if e = tx.QueryRowContext(ctx, roleGranted, s.ID, s.namespace, s.database).Scan(&granted); e != nil {
		return nil, e
	}
	if !granted {
		return nil, denied
	}
	sources, e := json.Marshal(s.sources)
	if e != nil {
		return nil, e
	}
	rows, e := tx.QueryContext(ctx, lookup, s.ID, s.namespace, pq.Array(s.classes), string(sources), pq.Array(terms), limit*8)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := &searchResult{hits: make([]hit, 0, limit)}
	for rows.Next() {
		var c candidate
		if e := rows.Scan(&c.source, &c.identifier, &c.title, &c.body, &c.status, &c.stamp, &c.path); e != nil {
			return nil, e
		}
		out.add(c, home, s.Pin, terms[0])
		if len(out.hits) == limit {
			break
		}
	}
	return out, rows.Err()
}

// Search revalidates the Mac's pinned registration at each request. Return
// only fixed errors outside the reader, never configuration/driver errors.
func Search(ctx context.Context, home, roleID, pin, query string, limit int) (any, error) {
	return search(ctx, home, roleID, pin, query, limit, socketDir)
}

func search(ctx context.Context, home, roleID, pin, query string, limit int, dir string) (any, error) {
	query = strings.TrimSpace(query)
	terms := strings.Fields(query)
	if ctx.Err() != nil || !utf8.ValidString(query) || strings.IndexFunc(query, unicode.IsControl) >= 0 || utf8.RuneCountInString(query) > 160 || len(terms) < 1 || len(terms) > 8 || limit < 1 || limit > 10 {
		return nil, denied
	}
	s, e := resolve(home, roleID, pin)
	if e != nil {
		return nil, denied
	}
	db, e := localDB(s.database, dir)
	if e != nil {
		return nil, denied
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	result, e := run(ctx, db, home, s, terms, limit)
	if e != nil || ctx.Err() != nil {
		return nil, denied
	}
	if _, e = resolve(home, roleID, pin); e != nil {
		return nil, denied
	}
	return result.response(), nil
}
