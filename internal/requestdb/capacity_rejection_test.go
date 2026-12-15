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
