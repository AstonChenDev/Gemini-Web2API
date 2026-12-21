package requestdb

import (
	"database/sql"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/balancer"
	"github.com/Mag1cFall/Gemini-Web2API/internal/logging"
)

func TestCapacityRejectionAcrossUsageAndMigratedRollups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "requests.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	at := time.Now().Add(-time.Hour)
	from, to := localDay(at.UnixMilli())
	message := balancer.ErrNoRequestSlot.Error()
	for _, info := range []logging.RequestInfo{
		{ID: "ok", Status: http.StatusOK, State: logging.StateCompleted, Usage: &logging.Usage{TotalTokens: 12}},
		{ID: "cancelled", Status: logging.StatusClientClosed, State: logging.StateCancelled},
		{ID: "full", Status: http.StatusServiceUnavailable, State: logging.StateFailed, Error: message},
		{ID: "cooling", Status: http.StatusServiceUnavailable, State: logging.StateFailed, Error: message + " (rate limited)"},
		{ID: "upstream", Status: http.StatusServiceUnavailable, State: logging.StateFailed, Error: "upstream returned HTTP 503"},
		{ID: "account", Status: http.StatusServiceUnavailable, State: logging.StateFailed, Error: message, Account: "one"},
		{
			ID: "after-attempt", Status: http.StatusServiceUnavailable, State: logging.StateFailed, Error: message,
			Attempts: []logging.Attempt{{Account: "one", Status: http.StatusServiceUnavailable}},
		},
	} {
		info.StartedAt = at
		store.Record(info, nil)
		if info.ID == "full" {
			store.Record(info, nil)
		}
	}
	store.flush()

	assertUsage := func(store *Store) {
		t.Helper()
		for _, source := range []source{fromRequests, fromHours, fromDays} {
			var totals aggregate
			if err := store.scan(t.Context(), segment{from: from, to: to, source: source}, nil, totals.add); err != nil {
				t.Fatal(err)
			}
			stats := totals.stats()
			if stats.Requests != 7 || stats.Succeeded != 1 || stats.Failed != 3 ||
				stats.CapacityRejected != 2 || stats.Canceled != 1 || stats.TotalTokens != 12 {
				t.Fatalf("source %v statistics: %+v", source, stats)
			}
		}
		page, err := store.Records(t.Context(), UsageRecordQuery{From: time.UnixMilli(from), To: time.UnixMilli(to), Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) != 7 {
			t.Fatalf("got %d records, want 7", len(page.Items))
		}
		for _, row := range page.Items {
			if row.CapacityRejected != (row.ID == "full" || row.ID == "cooling") {
				t.Errorf("record %q capacity rejected = %v", row.ID, row.CapacityRejected)
			}
		}
	}
	assertUsage(store)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	// 模拟升级前的派生表，原始记录应能重建两个时间粒度的容量统计。
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = legacy.Close() })
	for _, table := range rollupTables {
		if _, err := legacy.Exec("ALTER TABLE " + table + " DROP COLUMN capacity_rejected"); err != nil {
			t.Fatal(err)
		}
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	migrated, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = migrated.Close() })
	assertUsage(migrated)
}

// TestForkLedgerUpgrade 验证旧版账本在升级和再次启动后能同时保存容量拒绝、工具调用与会话清理记录。
func TestForkLedgerUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "requests.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Minute)
	store.Record(logging.RequestInfo{ID: "full", StartedAt: at, State: logging.StateFailed,
		Status: http.StatusServiceUnavailable, Error: balancer.ErrNoRequestSlot.Error()}, nil)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	// 还原二开版 v0.2.3 的表结构，保留原始请求和容量统计。
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	for _, statement := range []string{
		"ALTER TABLE requests DROP COLUMN local_mcp",
		"DROP TABLE pending_chats",
		"ALTER TABLE model_renames ADD COLUMN hash TEXT NOT NULL DEFAULT ''",
		"INSERT INTO model_renames VALUES ('gemini-4-neon','gemini-neon','test')",
	} {
		if _, err := legacy.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	chat := PendingChat{CID: "test", Account: "one", Mode: 3, Level: 1}
	for i := 0; i < 2; i++ {
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		renames, catalogs, err := db.LoadModelNames()
		if err != nil || renames["gemini-4-neon"].Current != "gemini-neon" {
			t.Fatalf("改名记录读取失败: %v %v", renames, err)
		}
		if i == 0 {
			if err := db.SaveModelNames("one", catalogs["one"], renames); err != nil {
				t.Fatal(err)
			}
			if err := db.SavePendingChat(t.Context(), chat); err != nil {
				t.Fatal(err)
			}
			db.Record(logging.RequestInfo{ID: "tool", StartedAt: at, Account: "one", State: logging.StateCompleted, Status: http.StatusOK, LocalMCP: true}, nil)
			db.flush()
		}
		chats, err := db.PendingChats(t.Context())
		if err != nil || len(chats) != 1 || chats[0] != chat {
			t.Fatalf("待清理会话: %+v, %v", chats, err)
		}
		page, err := db.Records(t.Context(), UsageRecordQuery{From: at.Add(-time.Minute), To: at.Add(time.Minute), Limit: 10})
		if err != nil || len(page.Items) != 2 {
			t.Fatalf("请求记录: %d, %v", len(page.Items), err)
		}
		for _, row := range page.Items {
			if row.CapacityRejected != (row.ID == "full") || row.LocalMCP != (row.ID == "tool") {
				t.Fatalf("请求 %s 容量拒绝=%v 本机工具=%v", row.ID, row.CapacityRejected, row.LocalMCP)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
