package balancer

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/gemini"
)

func TestAcquireForModelRejectsBusySlots(t *testing.T) {
	pool := NewAccountPool(time.Minute, time.Minute)
	for _, id := range []string{"first", "second"} {
		client, err := gemini.NewClient(gemini.AccountSource{ID: id, Concurrency: 1, DisableTelemetry: true}, "", false)
		if err != nil {
			t.Fatal(err)
		}
		pool.Add(client, id)
	}
	_, first, releaseFirst, err := pool.AcquireForModel(t.Context(), "existing-session", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseFirst()

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, _, _, err := pool.AcquireForModel(ctx, "existing-session", "", nil); !errors.Is(err, ErrNoRequestSlot) {
		t.Fatalf("session bound to a busy account: got %v, want ErrNoRequestSlot", err)
	}
	_, second, releaseSecond, err := pool.AcquireForModel(ctx, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if releaseSecond != nil {
			releaseSecond()
		}
	})
	if second == first {
		t.Fatal("unbound request did not use the idle account")
	}
	if _, _, _, err := pool.AcquireForModel(ctx, "new-session", "", nil); !errors.Is(err, ErrNoRequestSlot) {
		t.Fatalf("all accounts busy: got %v, want ErrNoRequestSlot", err)
	}
	if _, bound := pool.sessions["new-session"]; bound {
		t.Fatal("rejected request bound the session")
	}
	releaseSecond()
	releaseSecond = nil
	_, id, release, err := pool.AcquireForModel(ctx, "new-session", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if id != second {
		t.Fatalf("got account %q, want released account %q", id, second)
	}
}

func TestAcquireForModelConcurrentOverflow(t *testing.T) {
	const slots, requests = 2, 12
	pool := NewAccountPool(time.Minute, time.Minute)
	client, err := gemini.NewClient(gemini.AccountSource{ID: "account", Concurrency: slots, DisableTelemetry: true}, "", false)
	if err != nil {
		t.Fatal(err)
	}
	pool.Add(client, "account")
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	type result struct {
		release func()
		err     error
	}
	begin := make(chan struct{})
	results := make(chan result, requests)
	for range requests {
		go func() {
			<-begin
			_, _, release, err := pool.AcquireForModel(ctx, "", "", nil)
			results <- result{release: release, err: err}
		}()
	}
	close(begin)

	admitted := 0
	for range requests {
		got := <-results
		switch {
		case got.err == nil:
			admitted++
			defer got.release()
		case !errors.Is(got.err, ErrNoRequestSlot):
			t.Errorf("overflow error = %v, want ErrNoRequestSlot", got.err)
		}
	}
	if admitted != slots {
		t.Fatalf("admitted %d requests, want %d", admitted, slots)
	}
}
