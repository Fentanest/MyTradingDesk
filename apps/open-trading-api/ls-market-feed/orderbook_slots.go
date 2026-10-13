package main

// Orderbook slots of one realtime session (F1 D3·D6, user decision 9/24 "LS 호가 방식 B").
//
// A session subscribes a symbol's orderbook only when the symbol belongs to a
// live bot (the entry gate needs it) or a desk has it open. Every other symbol
// takes one slot (trade). Desk orderbooks use slots each session keeps out of
// the planning budget: LS 5 of 200, KIS 1 of 41. When a desk moves on, its
// orderbook is released without a reconnect (releaseRegistrations).

import (
	"sort"
	"sync"
	"time"
)

const (
	lsDeskOrderbookSlots  = 5
	kisDeskOrderbookSlots = 1
)

type quoteSlots struct {
	mu   sync.RWMutex
	live map[string]bool // symbolIdentityKey -> live bot orderbook
	desk map[string]bool // symbolIdentityKey -> desk orderbook (reserved slots)
}

func (q *quoteSlots) wants(id string) bool {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return q.live[id] || q.desk[id]
}

func (q *quoteSlots) isLive(id string) bool {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return q.live[id]
}

// setLive marks or clears a live-bot orderbook and reports a change.
func (q *quoteSlots) setLive(id string, live bool) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.live == nil {
		q.live = map[string]bool{}
	}
	if q.live[id] == live {
		return false
	}
	if live {
		q.live[id] = true
	} else {
		delete(q.live, id)
	}
	return true
}

// setDesk replaces the desk orderbook set and reports a change.
func (q *quoteSlots) setDesk(ids []string) bool {
	next := make(map[string]bool, len(ids))
	for _, id := range ids {
		next[id] = true
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(next) == len(q.desk) {
		same := true
		for id := range next {
			if !q.desk[id] {
				same = false
				break
			}
		}
		if same {
			return false
		}
	}
	q.desk = next
	return true
}

func (q *quoteSlots) deskList() []string {
	q.mu.RLock()
	defer q.mu.RUnlock()
	out := make([]string, 0, len(q.desk))
	for id := range q.desk {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// deskSlots is how many desk orderbooks the session may carry.
func (s *Shard) deskSlots() int {
	if s.isKIS() {
		return kisDeskOrderbookSlots
	}
	return lsDeskOrderbookSlots
}

// pickDeskOrderbooks chooses, for one session, the most recently opened desk
// symbols it carries that have no live-bot orderbook, up to its desk slots.
func (s *Shard) pickDeskOrderbooks(demand map[string]time.Time) []string {
	type candidate struct {
		id    string
		until time.Time
	}
	var candidates []candidate
	for _, symbol := range s.symbolSnapshot() {
		if !s.accepts(symbol) {
			continue
		}
		id := symbolIdentityKey(symbol)
		until, open := demand[id]
		if !open || s.quotes.isLive(id) {
			continue
		}
		candidates = append(candidates, candidate{id, until})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].until.Equal(candidates[j].until) {
			return candidates[i].until.After(candidates[j].until)
		}
		return candidates[i].id < candidates[j].id
	})
	limit := s.deskSlots()
	if len(candidates) < limit {
		limit = len(candidates)
	}
	out := make([]string, 0, limit)
	for _, c := range candidates[:limit] {
		out = append(out, c.id)
	}
	return out
}

// registrationPacer spaces every LS realtime registration and release this
// process sends. LS limits them per public IP (2025-03-17 notice: 100 per
// second across all TRs, then a 1 s block). Sessions pace themselves (30 ms),
// but several keys' sessions registering together — the 07:55 rebuild — would
// pass the IP limit, so they share one pacer at 80 per second.
type registrationPacer struct {
	mu   sync.Mutex
	next time.Time
	gap  time.Duration
}

var lsRegistrationPacer = &registrationPacer{gap: time.Second / 80}

// reserve returns when the caller may send its next registration.
func (p *registrationPacer) reserve(now time.Time) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	at := p.next
	if at.Before(now) {
		at = now
	}
	p.next = at.Add(p.gap)
	return at
}
