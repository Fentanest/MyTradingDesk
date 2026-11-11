package main

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func TestN17ReceiptExactSizeMatchesStandardMarshal(t *testing.T) {
	for _, tc := range []struct {
		name     string
		empty    bool
		retained uint64
		marker   string
	}{
		{name: "empty-zero", empty: true},
		{name: "escaped-unicode-floats", retained: math.MaxUint64, marker: "<>&\"\\\n한글\u2028\u2029😀"},
		{name: "multiple-markers-and-digits", retained: 10000000000000000000, marker: "log_truncated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := n17ReceiptBody{SchemaVersion: 1, ProducerRevision: "rev<>&\n한글\u2028😀", AuthorityEpochID: fixtureEpoch, Owners: []n17ReceiptOwner{}, Changes: []n17ReceiptChange{}, Flushes: []n17ReceiptFlush{}, Failures: []n17ReceiptFailure{}, TruncatedRanges: []n17TruncatedRange{}}
			if !tc.empty {
				body.BootTransition = &n17BootTransition{FirstRevisionOfThisBoot: 123}
				body.Owners = []n17ReceiptOwner{{OwnerID: "owner\"\\😀", Sink: authorityTestSink("005930")}}
			}
			base, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.empty {
				body.Changes = []n17ReceiptChange{{Kind: "<>&\n한글", OwnerID: "😀"}, {Kind: "second"}}
				body.Flushes = []n17ReceiptFlush{{Open: 1e-6, High: 1e21, Low: math.Copysign(0, -1), Close: 1e-9, Volume: math.MaxFloat64, Origin: "<>&\u2028\u2029😀"}, {Close: 0.000001, Origin: "second"}}
				applied := false
				body.Failures = []n17ReceiptFailure{{Stage: "\"\\\n😀", ObserveApplied: &applied}}
				body.TruncatedRanges = []n17TruncatedRange{{FromRevision: 1, ToRevision: math.MaxUint64, Kind: tc.marker}, {FromRevision: 3, ToRevision: 4, Kind: "backlog_truncated", At: "legacy\n"}}
			}
			body.RetainedFromRevision = tc.retained
			eventBytes := 0
			for _, v := range body.Changes {
				raw, _ := json.Marshal(v)
				eventBytes += len(raw)
			}
			for _, v := range body.Flushes {
				raw, _ := json.Marshal(v)
				eventBytes += len(raw)
			}
			for _, v := range body.Failures {
				raw, _ := json.Marshal(v)
				eventBytes += len(raw)
			}
			size, err := n17ReceiptBodySize(len(base), eventBytes, [3]int{len(body.Changes), len(body.Flushes), len(body.Failures)}, tc.retained, body.TruncatedRanges)
			if err != nil {
				t.Fatal(err)
			}
			actual, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			if size != len(actual)+1 {
				t.Fatalf("size=%d actual-with-newline=%d", size, len(actual)+1)
			}
		})
	}
}

func TestN17ReceiptCachesCanonicalLengthNotRawSpelling(t *testing.T) {
	p := newN17TestPublisher(t, true)
	now := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return now }
	p.publicationRevision = 11
	raw := json.RawMessage(`{"publication_revision":11,"origin":"<>&한글😀\u2028","o":1e-6,"h":1e21,"l":-0.0000,"c":1e-9,"v":2.5000,"at":"2026-11-12T00:00:00Z","ignored_extra":"not emitted"}`)
	p.events = append(p.events, n17ReceiptLogEntry{Kind: "flush", Revision: 11, At: now, Raw: raw})
	if err := p.PublishNow(); err != nil {
		t.Fatal(err)
	}
	cached := p.events[0]
	canonical, err := json.Marshal(cached.flush)
	if err != nil {
		t.Fatal(err)
	}
	if cached.encodedLen != len(canonical) {
		t.Fatalf("cached=%d canonical=%d", cached.encodedLen, len(canonical))
	}
	if cached.encodedLen == len(raw) {
		t.Fatal("fixture did not distinguish normalized JSON from original spelling")
	}
	if err := p.PublishNow(); err != nil {
		t.Fatal(err)
	} // length and decoded caches survive publication.
}
