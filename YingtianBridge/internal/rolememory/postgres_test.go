package rolememory

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
)

// Set YTB_TEST_POSTGRES_BIN to a trusted absolute PostgreSQL bin directory.
// This test never attaches to the existing server. It launches a fresh cluster
// with TCP disabled and a private socket in a 0700 temporary directory.
func testDatabase(t *testing.T) (string, *sql.DB) {
	t.Helper()
	bin := os.Getenv("YTB_TEST_POSTGRES_BIN")
	if bin == "" {
		t.Skip("set YTB_TEST_POSTGRES_BIN to exercise the disposable local PostgreSQL test")
	}
	if !filepath.IsAbs(bin) {
		t.Fatal("need absolute bin path")
	}
	dir, e := os.MkdirTemp("/tmp", "ytb-mem-")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := os.RemoveAll(dir); e != nil {
			t.Error(e)
		}
	})
	env := []string{"HOME=" + dir, "PATH=" + bin + ":/usr/bin:/bin", "LC_ALL=C"}
	data := filepath.Join(dir, "data")
	init := exec.Command(filepath.Join(bin, "initdb"), "-D", data, "-E", "UTF8", "--locale=C", "--no-sync", "--auth-local=trust", "--auth-host=reject")
	init.Env = env
	if b, e := init.CombinedOutput(); e != nil {
		t.Fatalf("init: %s: %v", b, e)
	}
	var logs bytes.Buffer
	pg := exec.Command(filepath.Join(bin, "postgres"), "-D", data, "-k", dir, "-p", "5432", "-c", "listen_addresses=", "-c", "unix_socket_permissions=0700", "-c", "fsync=off")
	pg.Env = env
	pg.Stderr = &logs
	if e := pg.Start(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		pg.Process.Signal(os.Interrupt)
		if e := pg.Wait(); e != nil {
			t.Errorf("disposable cluster: %v: %s", e, logs.String())
		}
	})
	account, e := user.Current()
	if e != nil {
		t.Fatal(e)
	}
	connector, e := pq.NewConnectorConfig(pq.Config{Host: dir, Port: 5432, Database: "postgres", User: account.Username, Passfile: os.DevNull + "/.pgpass",
		SSLMode: pq.SSLModeDisable, ClientEncoding: "UTF8", Datestyle: "ISO, MDY", ConnectTimeout: time.Second})
	if e != nil {
		t.Fatal(e)
	}
	db := sql.OpenDB(connector)
	t.Cleanup(func() { db.Close() })
	for deadline := time.Now().Add(6 * time.Second); ; time.Sleep(40 * time.Millisecond) {
		if e := db.PingContext(t.Context()); e == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal(e)
		}
	}
	return dir, db
}

const seed = `
CREATE SCHEMA agent_memory;
SET search_path TO agent_memory;
CREATE TABLE agents(agent_id text,primary_namespace text,enabled boolean,semantic_memory_enabled boolean);
INSERT INTO agents VALUES('alpha','agent.alpha',true,true);
CREATE TABLE threads(agent_id text,status text,is_current boolean);
INSERT INTO threads VALUES('alpha','active',true);
CREATE TABLE namespace_grants(agent_id text,namespace text,permission text);
INSERT INTO namespace_grants VALUES('alpha','agent.alpha','read');
CREATE TABLE memory_records(
 record_id uuid DEFAULT gen_random_uuid(), owner_agent_id text DEFAULT 'alpha',
 namespace text DEFAULT 'agent.alpha',classification text DEFAULT 'internal',
 status text DEFAULT 'active', memory_type text DEFAULT 'fact', effective_from timestamptz,effective_to timestamptz,
 title text DEFAULT 'demo',content text DEFAULT 'SAMPLE 采购',updated_at timestamptz DEFAULT now(),source_locator text DEFAULT 'lab',metadata jsonb DEFAULT '{}'::jsonb
);
INSERT INTO memory_records(title,status) VALUES('allowed','confirmed'),('skip candidate','provisional'),('skip history','superseded');
INSERT INTO memory_records(source_locator,metadata) VALUES
 ('codex://thread/test-id/candidate','{"submitted_by":"alpha","source_kind":"historical_chat_episode"}');
UPDATE memory_records SET source_locator='codex://thread/test-id/candidate' WHERE title='allowed';
INSERT INTO memory_records(owner_agent_id) VALUES ('beta');
INSERT INTO memory_records(namespace) VALUES ('shared');
INSERT INTO memory_records(memory_type) VALUES ('episode');
INSERT INTO memory_records(classification) VALUES ('secret'),('people_restricted');
INSERT INTO memory_records(source_locator) VALUES ('codex://dialog');
INSERT INTO memory_records(effective_from) VALUES (now()+interval '1 hour');
INSERT INTO memory_records(effective_to) VALUES (now()-interval '1 hour');
INSERT INTO memory_records(content) VALUES ('sample 采购 password=not-for-release');
CREATE TABLE sources(source_type text,source_id text,owner_agent_id text,namespace text,classification text,enabled boolean,config jsonb);
INSERT INTO sources VALUES ('files','doc','alpha','agent.alpha','internal',true,'{"semantic_index":true,"ingestion":"document"}');
CREATE TABLE source_grants(agent_id text,source_id text,permission text);
INSERT INTO source_grants VALUES ('alpha','doc','read');
CREATE TABLE documents(document_id int,source_id text,title text,source_locator text);
CREATE TABLE document_versions(version_id int,document_id int,status text,source_modified_at timestamptz);
CREATE TABLE chunks(chunk_id uuid DEFAULT gen_random_uuid(),version_id int,content text);
INSERT INTO chunks(version_id,content) VALUES(1,'Sample 采购'),(2,'sample 采购 expired');
CREATE TABLE retrieval_logs(item text);
`

func TestDisposablePostgres(t *testing.T) {
	dir, db := testDatabase(t)
	h := fixture(t)
	path := h + "/lab.txt"
	write(t, path, "not read by query")
	stat, e := os.Stat(path)
	if e != nil {
		t.Fatal(e)
	}
	execSQL := func(stmt string, args ...any) {
		t.Helper()
		if _, e := db.ExecContext(t.Context(), stmt, args...); e != nil {
			t.Fatal(e)
		}
	}
	execSQL(seed)
	execSQL("INSERT INTO agent_memory.documents VALUES(1,'doc','document',$1)", path)
	execSQL("INSERT INTO agent_memory.document_versions VALUES(1,1,'active',$1),(2,1,'superseded',$1)", stat.ModTime())
	for _, key := range []string{"PGUSER", "PGOPTIONS", "PGHOST", "PGPORT", "PGDATABASE", "PGSERVICE", "PGPASSWORD", "PGSERVICEFILE", "PGPASSFILE"} {
		t.Setenv(key, "must-not-inherit")
	}
	r, e := List(t.Context(), h)
	if e != nil {
		t.Fatal(e)
	}
	ro, e := localDB("postgres", dir)
	if e != nil {
		t.Fatal(e)
	}
	defer ro.Close()
	var readOnly string
	if e := ro.QueryRow("SHOW transaction_read_only").Scan(&readOnly); e != nil || readOnly != "on" {
		t.Fatalf("read only: %s %v", readOnly, e)
	}
	check := func(q string, n int) map[string]any {
		t.Helper()
		data, e := search(t.Context(), h, "alpha", r[0].Pin, q, 10, dir)
		if e != nil {
			s, _ := resolve(h, "alpha", r[0].Pin)
			_, inner := run(t.Context(), ro, h, s, strings.Fields(q), 10)
			t.Fatalf("query: %v %v", e, inner)
		}
		rows := data.(map[string]any)["results"].([]hit)
		b, _ := json.Marshal(data)
		if len(rows) != n || strings.Contains(string(b), h) || strings.Contains(string(b), "password") {
			t.Fatalf("unexpected query: %s", b)
		}
		for _, row := range rows {
			if row.Title != "allowed" && row.Title != "document" {
				t.Fatalf("unapproved: %+v", row)
			}
		}
		return data.(map[string]any)
	}
	first := check("采购 sample", 2)
	raw, _ := json.Marshal(first["results"])
	if first["filteredCount"] != 2 || first["staleCount"] != 0 || bytes.Contains(raw, []byte(`"stale"`)) ||
		!strings.Contains(first["notice"].(string), "过滤") {
		t.Fatal("expected one unsafe locator and one hard secret, no stale results")
	}
	empty := check("%", 0)
	if empty["filteredCount"] != 0 || empty["staleCount"] != 0 || strings.Contains(empty["notice"].(string), "过滤") {
		t.Fatal("unexpected empty-result metadata")
	}
	check("' OR true --", 0)
	check("sample unknown", 0)
	execSQL("UPDATE agent_memory.sources SET config=config-'semantic_index'")
	check("sample", 2)
	execSQL(`UPDATE agent_memory.sources SET config=config||'{"semantic_index":false}'`)
	check("sample", 1)
	execSQL("UPDATE agent_memory.sources SET config=config-'semantic_index'")
	execSQL("DELETE FROM agent_memory.source_grants")
	check("sample", 1)
	execSQL("INSERT INTO agent_memory.source_grants VALUES('alpha','doc','read')")
	execSQL("UPDATE agent_memory.sources SET classification='secret'")
	check("sample", 1)
	execSQL("UPDATE agent_memory.sources SET classification='internal'")
	if e := os.Chtimes(path, time.Now(), stat.ModTime().Add(time.Hour)); e != nil {
		t.Fatal(e)
	}
	changed := check("sample", 2)
	if changed["staleCount"] != 1 || changed["filteredCount"] != 2 || !strings.Contains(changed["notice"].(string), "过期") {
		t.Fatal("missing stale or filtering notice")
	}
	for _, row := range changed["results"].([]hit) {
		if row.Stale != (row.Source == "document") || row.Excerpt != "Sample 采购" && row.Source == "document" {
			t.Fatal("expected a stale indexed document and fresh memory")
		}
	}
	// The eighth candidate must still be eligible after seven rejections.
	execSQL(`INSERT INTO agent_memory.memory_records(title,content,updated_at)
		SELECT 'credential', 'morehits ' || repeat('x', 400) || ' password=blocked', now()
		FROM generate_series(1,6)`)
	execSQL(`INSERT INTO agent_memory.memory_records(title,content,updated_at) VALUES
		('cookie=blocked','morehits', now()),
		('资料 file:///fixture/private','morehits /Users/example/hidden 12345678-abcd-1234-abcd-123456789abc 结束',now()-interval '1 day')`)
	data, e := search(t.Context(), h, "alpha", r[0].Pin, "morehits", 1, dir)
	if e != nil {
		t.Fatal(e)
	}
	result := data.(map[string]any)
	hits := result["results"].([]hit)
	if len(hits) != 1 || result["filteredCount"] != 7 || result["staleCount"] != 0 ||
		hits[0].Title != "资料 [隐去]" || hits[0].Excerpt != "morehits [隐去] [隐去] 结束" {
		t.Fatal("candidate window, hard filtering, or title/body redaction failed")
	}
	execSQL("UPDATE agent_memory.threads SET is_current=false")
	if _, e := search(t.Context(), h, "alpha", r[0].Pin, "sample", 5, dir); e == nil {
		t.Fatal("inactive role route ignored")
	}
	execSQL("UPDATE agent_memory.threads SET is_current=true")
	execSQL("DELETE FROM agent_memory.namespace_grants")
	if _, e := search(t.Context(), h, "alpha", r[0].Pin, "sample", 5, dir); e == nil {
		t.Fatal("revoked grant ignored")
	}
	var n int
	if e := db.QueryRow("SELECT count(*) FROM agent_memory.retrieval_logs").Scan(&n); e != nil || n != 0 {
		t.Fatal("unexpected retrieval log")
	}
}
