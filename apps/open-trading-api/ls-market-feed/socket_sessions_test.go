package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

type reservationCloseConn struct {
	net.Conn
	closeSocket func() error
}

func (c reservationCloseConn) Close() error { return c.closeSocket() }

func TestShardReservationRequiresCloseEvidenceAfterRejectedHandshake(t *testing.T) {
	// A rejected handshake can leave a transport whose Close failed, without
	// returning a websocket.Conn to serve. Exercise that actual dial path.
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer peer.Close()
	for _, tc := range []struct {
		name         string
		closeFails   bool
		wantState    string
		wantReleases int
	}{
		{name: "confirmed", wantState: "released", wantReleases: 1},
		{name: "unconfirmed", closeFails: true, wantState: "close_unconfirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var granted uint64
			var dials, closeCalls, releases int
			var closed bool
			f := n9PeerMockStartup(t, func() int { return http.StatusOK }, func(ctx context.Context, network, _ string) (net.Conn, error) {
				dials++
				if granted != 1 {
					t.Errorf("dial started with granted revision %d, want 1", granted)
				}
				raw, err := (&net.Dialer{}).DialContext(ctx, network, strings.TrimPrefix(peer.URL, "http://"))
				if err != nil {
					return nil, err
				}
				t.Cleanup(func() { _ = raw.Close() })
				return reservationCloseConn{Conn: raw, closeSocket: func() error {
					closeCalls++
					if tc.closeFails {
						return errors.New("fixture Close failed")
					}
					err := raw.Close()
					closed = err == nil
					return err
				}}, nil
			})
			post := f.wsSessions.post
			f.wsSessions.post = func(ctx context.Context, path string, request, response any) error {
				q := request.(map[string]any)
				switch q["action"] {
				case "reserve":
					if q["slot"] != "0" || q["revision"] != uint64(1) {
						t.Fatalf("wrong reservation slot or revision: %v", q)
					}
				case "release":
					releases++
					if !closed || q["close_completed"] != true || q["slot"] != "0" || q["revision"] != granted {
						t.Errorf("release sent without matching completed Close: closed=%t request=%v", closed, q)
					}
				}
				err := post(ctx, path, request, response)
				if err == nil && q["action"] == "reserve" {
					granted = response.(*socketSessionSnapshot).Slots[0].Revision
				}
				return err
			}
			s := NewShard(0, f.cfg, "synthetic-only", nil, nil, f.sessionLabel, false)
			s.wsSessions, s.wsSessionSlot = f.wsSessions, "0"
			if err := s.serve(context.Background()); !errors.Is(err, websocket.ErrBadHandshake) {
				t.Fatalf("expected rejected handshake, got %v", err)
			}
			view := f.wsSessions.View()
			if granted != 1 || dials != 1 || closeCalls != 1 || releases != tc.wantReleases || view.Slots["0"] != tc.wantState {
				t.Fatalf("grant=%d dials=%d close attempts=%d releases=%d slot state=%q", granted, dials, closeCalls, releases, view.Slots["0"])
			}
		})
	}
}

func TestSocketReservationUnknownReplyKeepsSlotUntilExplicitCloseReturn(t *testing.T) {
	m := newSocketSessions()
	events := []string{}
	held, releaseCalls := 0, 0
	m.post = func(_ context.Context, _ string, request any, response any) error {
		q := request.(map[string]any)
		action := q["action"].(string)
		revision, _ := q["revision"].(uint64)
		event := action
		if revision > 0 {
			event += ":" + strconv.FormatUint(revision, 10)
		}
		events = append(events, event)
		reply := socketSessionSnapshot{SchemaVersion: 1, Limit: 3, Complete: true, ObservedAt: "2026-11-13T03:00:00Z", Owners: map[string]string{"ls-market-feed": m.boot, "core-engine": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}}
		switch action {
		case "status", "start":
		case "reserve":
			if held != 0 {
				t.Fatal("new reservation before close return", events)
			}
			held = 1
			if revision == 1 {
				return errors.New("fixture lost grant reply")
			}
			reply.Slots = []socketSessionRow{{Caller: "ls-market-feed", BootID: m.boot, Slot: "0", Revision: revision, State: "reserved"}}
		case "release":
			if q["close_completed"] != true || revision != 1 {
				t.Fatal("wrong close evidence", q)
			}
			releaseCalls++
			if releaseCalls == 1 {
				return errors.New("fixture return not delivered")
			}
			held = 0
			reply.Slots = []socketSessionRow{{Caller: "ls-market-feed", BootID: m.boot, Slot: "0", Revision: revision, State: "released"}}
		default:
			t.Fatal(action)
		}
		reply.Occupied = held
		*response.(*socketSessionSnapshot) = reply
		return nil
	}
	if revision, err := m.Reserve(context.Background(), "0"); err == nil || revision != 0 || held != 1 || m.View().State != "release_pending" {
		t.Fatal("unknown grant was treated as absent", revision, err, held, m.View())
	}
	revision, err := m.Reserve(context.Background(), "0")
	if err != nil || revision != 2 || held != 1 {
		t.Fatal(revision, err, held)
	}
	want := []string{"status", "start", "reserve:1", "release:1", "release:1", "reserve:2"}
	if !reflect.DeepEqual(events, want) {
		t.Fatal(events)
	}
	if err := m.Closed(context.Background(), "0", revision, false); err == nil || held != 1 || m.View().State != "close_unconfirmed" {
		t.Fatal("unconfirmed close freed a slot", err, held, m.View())
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatal("unconfirmed close was transmitted", events)
	}
}
