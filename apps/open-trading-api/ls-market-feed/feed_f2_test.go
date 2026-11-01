package main

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestF1RebuildPublicationSignal(t *testing.T) {
	url, frames, ended := gracefulServer(t)
	bus, _ := observationTestBus(t, observationTestStore())
	s := NewShard(0, Config{WSURL: url, FeedMode: "unified", Subscribe: []string{"trade"}}, "synthetic", []Symbol{{Market: "kospi", Shcode: "005930"}}, bus, func() string { return "본장" }, false)
	parent, signalCancel := context.WithCancel(context.Background())
	defer signalCancel()
	f := n9PeerMockStartup(t, func() int { return 200 }, func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, strings.TrimPrefix(url, "ws://"))
	})
	f.bus = bus
	child, childCancel := f.processContext(parent)
	defer childCancel()
	shards := []*Shard{s}
	f.shards.Store(&shards)
	generation, generationCancel := context.WithCancel(child)
	defer generationCancel()
	f.cancel = generationCancel
	f.rootCtx = child
	f.shardWG.Add(1)
	go func() { defer f.shardWG.Done(); _ = s.serve(generation) }()
	select {
	case <-frames:
	case <-time.After(3 * time.Second):
		t.Fatal("no registration")
	}
	// startShards/rebuild can hold rebuildMu while run's deferred stopShards waits.
	f.rebuildMu.Lock()
	// Pause after the actual slow preparation, before startShards takes mu.
	// This used to publish the replacement while the old socket was still live.
	replacement, _, err := f.buildShards(child)
	if err != nil {
		f.rebuildMu.Unlock()
		t.Fatal(err)
	}
	if len(replacement) == 0 || replacement[0] == s || f.getShards()[0] != s {
		f.rebuildMu.Unlock()
		t.Fatal("preparation must keep the live generation published until the locked handover")
	}
	signalCancel()
	stopped := make(chan bool, 1)
	go func() { stopped <- f.stopShards(5 * time.Second) }()
	var endErr error
	select {
	case endErr = <-ended:
	case <-time.After(3 * time.Second):
		f.rebuildMu.Unlock()
		t.Fatal("no end")
	}
	f.rebuildMu.Unlock()
	<-stopped
	if !websocket.IsCloseError(endErr, 1000) {
		t.Fatalf("signal shutdown skipped graceful close: %v", endErr)
	}
}
