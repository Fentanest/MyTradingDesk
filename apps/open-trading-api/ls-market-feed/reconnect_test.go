package main

import (
	"testing"

	"github.com/fentanest/mytradingdesk/pkg/svckit/envx"
	"github.com/fentanest/mytradingdesk/pkg/svckit/kst"
)

func TestParseHHMM(t *testing.T) {
	cases := []struct {
		in     string
		hh, mm int
		ok     bool
	}{
		{"07:55", 7, 55, true},
		{"00:00", 0, 0, true},
		{"23:59", 23, 59, true},
		{" 9:05 ", 9, 5, true},
		{"24:00", 0, 0, false},
		{"07:60", 0, 0, false},
		{"7", 0, 0, false},
		{"", 0, 0, false},
		{"ab:cd", 0, 0, false},
	}
	for _, c := range cases {
		hh, mm, ok := kst.ParseHHMM(c.in)
		if ok != c.ok || (ok && (hh != c.hh || mm != c.mm)) {
			t.Fatalf("parseHHMM(%q) = (%d,%d,%v), want (%d,%d,%v)", c.in, hh, mm, ok, c.hh, c.mm, c.ok)
		}
	}
}

func TestEnvBoolDefault(t *testing.T) {
	if !envx.Bool("LS_FEED_RECONNECT_ENABLED_UNSET_XYZ", true) {
		t.Fatalf("unset env should return the default (true)")
	}
	t.Setenv("LS_FEED_RECONNECT_ENABLED_XYZ", "false")
	if envx.Bool("LS_FEED_RECONNECT_ENABLED_XYZ", true) {
		t.Fatalf("explicit false must override the default")
	}
	t.Setenv("LS_FEED_RECONNECT_ENABLED_XYZ", "1")
	if !envx.Bool("LS_FEED_RECONNECT_ENABLED_XYZ", false) {
		t.Fatalf("'1' must parse as true")
	}
}
