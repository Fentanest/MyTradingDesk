package main

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"testing"
)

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
