package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// The writer barrier runs between release calculation and additions.
// Apply a demand change there, deterministically, without sleeps or a broker.
func swP13F4Writer(t *testing.T) (*Feed, []string, demandInputs, func(func()), func() (Sub, string), map[Sub]bool) {
	t.Helper()
	feed, kis, _, _, codes, in := swP13F2FullFeed(t)
	in.watchDomestic = codes[:testKISSymbolCap-1]
	in.botDomestic = codes[:1]
	in.botLive = map[string]bool{"kr:" + codes[0]: true}
	feed.applyDemandChange(in)
	feed.applyDeskOrderbookDemand(map[string]time.Time{"kr:" + codes[2]: time.Now().Add(time.Minute)})
	if got := len(kis.registrations()); got != 41 {
		t.Fatalf("fixture: cap-1 trades + market/notices + live A + desk = %d, want 41", got)
	}
	changes := make(chan func(), 1)
	kis.afterRegistrationRelease = func() {
		select {
		case change := <-changes:
			change()
		default:
		}
	}
	kis.kis.approval = "fixture-approval"
	kis.regInterval = time.Nanosecond
	client, peer := observationPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- kis.register(ctx, client, 1) }()
	t.Cleanup(func() {
		cancel()
		client.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("registration writer: %v", err)
			}
		case <-time.After(testWaitLimit(t)):
			t.Error("registration writer did not exit")
		}
	})
	active := map[Sub]bool{}
	read := func() (Sub, string) {
		t.Helper()
		peer.SetReadDeadline(time.Now().Add(testWaitLimit(t)))
		_, raw, err := peer.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		var message struct {
			Header struct {
				Type string `json:"tr_type"`
			} `json:"header"`
			Body struct {
				Input struct {
					TR  string `json:"tr_id"`
					Key string `json:"tr_key"`
				} `json:"input"`
			} `json:"body"`
		}
		if err := json.Unmarshal(raw, &message); err != nil {
			t.Fatal(err)
		}
		sub := Sub{message.Body.Input.TR, message.Body.Input.Key}
		switch message.Header.Type {
		case "2":
			delete(active, sub)
		case "1":
			active[sub] = true
		default:
			t.Fatalf("unexpected registration: %s", raw)
		}
		if len(active) > 41 {
			t.Fatalf("wire registrations exceeded 41: %d after %s %v", len(active), message.Header.Type, sub)
		}
		return sub, message.Header.Type
	}
	for i := 0; i < 41; i++ {
		read()
	}
	if len(active) != 41 {
		t.Fatal("initial wire set must fill all 41 slots")
	}
	change := func(fn func()) {
		t.Helper()
		applied := make(chan struct{})
		changes <- func() { fn(); close(applied) }
		kis.wakeRegistrations()
		select {
		case <-applied:
		case <-time.After(testWaitLimit(t)):
			t.Fatal("writer did not reach controlled demand boundary")
		}
	}
	return feed, codes, in, change, read, active
}

func TestSWP13F4LiveReplacementAtFullWriterBoundary(t *testing.T) {
	feed, codes, in, change, read, active := swP13F4Writer(t)
	a, b := Sub{kisDomesticQuoteTR, codes[0]}, Sub{kisDomesticQuoteTR, codes[1]}
	// Symbols stay identical; only the live bot changes. The old writer has
	// already found no releases, then re-reads B and sends a 42nd registration.
	change(func() {
		in.botDomestic = codes[1:2]
		in.botLive = map[string]bool{"kr:" + codes[1]: true}
		feed.applyDemandChange(in)
	})
	if sub, kind := read(); sub != a || kind != "2" {
		t.Fatalf("first change must release A: %v %s", sub, kind)
	}
	if sub, kind := read(); sub != b || kind != "1" {
		t.Fatalf("second change must register B: %v %s", sub, kind)
	}
	if len(active) != 41 || active[a] || !active[b] || !active[Sub{kisDomesticQuoteTR, codes[2]}] {
		t.Fatal("replacement lost a live/desk book or exceeded capacity")
	}
	t.Log("controlled full-slot replacement: 41 -> 40 -> 41; A released before B registered")
}

func TestSWP13F4LiveRemovalAdditionWithDeskControl(t *testing.T) {
	feed, codes, in, change, read, active := swP13F4Writer(t)
	// Normal control: stop A and close the desk, then start only B and reopen
	// the desk. Both phases share the same poll boundary used in production.
	change(func() {
		feed.applyDeskOrderbookDemand(nil)
		in.botLive = nil
		feed.applyDemandChange(in)
	})
	for i := 0; i < 2; i++ {
		if sub, kind := read(); kind != "2" || sub.TrCd != kisDomesticQuoteTR {
			t.Fatalf("live/desk close must only release books: %v %s", sub, kind)
		}
	}
	if len(active) != 39 {
		t.Fatalf("removal-only control: %d slots, want 39", len(active))
	}
	change(func() {
		feed.applyDeskOrderbookDemand(map[string]time.Time{"kr:" + codes[2]: time.Now().Add(time.Minute)})
		in.botDomestic = codes[1:2]
		in.botLive = map[string]bool{"kr:" + codes[1]: true}
		feed.applyDemandChange(in)
	})
	for i := 0; i < 2; i++ {
		if sub, kind := read(); kind != "1" || sub.TrCd != kisDomesticQuoteTR {
			t.Fatalf("live/desk open must only add books: %v %s", sub, kind)
		}
	}
	if len(active) != 41 || active[Sub{kisDomesticQuoteTR, codes[0]}] ||
		!active[Sub{kisDomesticQuoteTR, codes[1]}] || !active[Sub{kisDomesticQuoteTR, codes[2]}] {
		t.Fatal("addition-only control did not preserve the live and reserved desk books")
	}
	t.Log("normal control: A off + desk closed 41 -> 39; B on + desk opened 39 -> 41")
}
