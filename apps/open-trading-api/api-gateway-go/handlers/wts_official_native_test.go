package handlers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func officialTestRoot(t *testing.T) (string, officialObject) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(slotContractDir(), "fixtures/official-calendar")
	raw, e := os.ReadFile(filepath.Join(dir, "parity.json"))
	if e != nil {
		t.Fatal(e)
	}
	var p officialObject
	if e = json.Unmarshal(raw, &p); e != nil {
		t.Fatal(e)
	}
	archive := filepath.Join(root, "shared/wts-official")
	if e = os.MkdirAll(filepath.Join(archive, "calendar-raw"), 0755); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(archive, "official-calendar.json"), oj(p["wire"]), 0644); e != nil {
		t.Fatal(e)
	}
	var manifest officialObject
	raw, e = os.ReadFile(filepath.Join(dir, "source-manifest.json"))
	if e != nil {
		t.Fatal(e)
	}
	_ = json.Unmarshal(raw, &manifest)
	for _, v := range oa(manifest["assets"]) {
		s := oo(v)
		raw, e = os.ReadFile(filepath.Join(dir, osText(s["path"])))
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(archive, "calendar-raw", osText(s["sha256"])+".json"), raw, 0644); e != nil {
			t.Fatal(e)
		}
	}
	return root, p
}
func TestOfficialGenerationReplayCacheFreshness(t *testing.T) {
	root, p := officialTestRoot(t)
	archive := filepath.Join(root, "shared/wts-official")
	genDir := filepath.Join(archive, "generations")
	if e := os.MkdirAll(genDir, 0755); e != nil {
		t.Fatal(e)
	}
	writeGeneration := func(doc officialObject) string {
		delete(doc, "generation_sha256")
		doc["generation_sha256"] = oh(doc)
		h := osText(doc["generation_sha256"])
		raw := oj(doc)
		if e := os.WriteFile(filepath.Join(genDir, h+".json"), raw, 0644); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(filepath.Join(archive, "official-calendar.json"), raw, 0644); e != nil {
			t.Fatal(e)
		}
		return h
	}
	// Replaying a generation is reused while every observed input is unchanged,
	// and the cached document is byte-identical to the published envelope.
	base := oc(p["wire"])
	base["producer_revision"] = wtsOfficialRevision()
	generation := writeGeneration(base)
	if _, e := wtsReadOfficialGeneration(root, generation); e != nil {
		t.Fatal(e)
	}
	cached, e := wtsReadOfficialGeneration(root, generation)
	if e != nil || !oe(cached.doc, base) {
		t.Fatalf("cached replay differs: %v", e)
	}
	key := officialReplayKey("generation", root, slotContractDir(), generation)
	if officialReplayCached(key) == nil {
		t.Fatal("generation replay not cached")
	}
	// A changed input must invalidate the parse (freshness), not return the rows
	// that were built from the previous bytes.
	source := oo(oo(cached.doc["sources"])["krx-annual-2026"])
	rawPath := filepath.Join(archive, "calendar-raw", osText(source["raw_sha256"])+".json")
	original, e := os.ReadFile(rawPath)
	if e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(rawPath, []byte("damaged"), 0644); e != nil {
		t.Fatal(e)
	}
	if officialReplayCached(key) != nil {
		t.Fatal("stale generation replay returned after input change")
	}
	degraded, e := wtsReadOfficialGeneration(root, generation)
	if e != nil || len(degraded.localFailures) == 0 {
		t.Fatalf("stale generation admitted: %v", e)
	}
	if e := os.WriteFile(rawPath, original, 0644); e != nil {
		t.Fatal(e)
	}
	// A new generation never inherits the previous generation's parse.
	next := oc(p["wire"])
	next["producer_revision"] = "replay-cache-next"
	nextGeneration := writeGeneration(next)
	updated, e := wtsReadOfficialGeneration(root, nextGeneration)
	if e != nil || updated.doc["generation_sha256"] != nextGeneration || osText(updated.doc["producer_revision"]) != "replay-cache-next" {
		t.Fatalf("new generation not replayed: %v", e)
	}
	if oe(updated.doc, cached.doc) {
		t.Fatal("stale generation returned for a new generation")
	}
}

func TestOfficialCalendarC1Parity(t *testing.T) {
	if got := plainOfficial("<b>&copy;&NotEqualTilde;&#x80;&#1;</b><unfinished"); got != "©≂̸€ <unfinished" {
		t.Fatalf("C1 HTML semantic parity: %q", got)
	}
	root, p := officialTestRoot(t)
	c, e := readOfficialCalendar(root, slotContractDir(), os.ReadFile)
	if e != nil {
		t.Fatal(e)
	}
	sample := oo(p["canonical_sample"])
	if oh(sample["value"]) != sample["sha256"] {
		t.Fatal("canonical hash")
	}
	for _, v := range oa(p["cases"]) {
		v := oo(v)
		r := c.entries[[2]string{osText(v["venue"]), osText(v["date"])}]
		for key, want := range oo(v["expected"]) {
			if !oe(r[key], want) {
				t.Fatalf("%v %s: %v != %v", v["date"], key, r[key], want)
			}
		}
	}
	for _, v := range oa(p["read_cases"]) {
		v := oo(v)
		now, _ := time.Parse(time.RFC3339Nano, osText(v["now"]))
		if got := c.decision(osText(v["venue"]), osText(v["date"]), now); !oe(got, v["expected"]) {
			t.Fatalf("decision %s != %s", oj(got), oj(v["expected"]))
		}
	}
	// Re-signing a fabricated proof never changes the independently replayed row.
	wire := oc(p["wire"])
	oo(oa(wire["entries"])[0])["state"] = "confirmed_open"
	delete(wire, "generation_sha256")
	wire["generation_sha256"] = oh(wire)
	_ = os.WriteFile(filepath.Join(root, "shared/wts-official/official-calendar.json"), oj(wire), 0644)
	if _, e = readOfficialCalendar(root, slotContractDir(), os.ReadFile); e == nil {
		t.Fatal("forged entry admitted")
	}
}
