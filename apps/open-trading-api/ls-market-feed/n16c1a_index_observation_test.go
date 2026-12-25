package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/httperr"
)

func n16c1aSession(date string) SessionState {
	return SessionState{CalendarState: "KnownOpen", MarketTradingDate: date, IsTradingDay: true, KrxPhase: KrxRegular, NxtPhase: NxtMain, Label: "본장"}
}

func n16c1aFrame(upcode, providerTime, jisu, volume string) (map[string]any, map[string]any) {
	return map[string]any{"tr_cd": indexObservationTR, "tr_key": upcode}, map[string]any{
		"upcode": upcode, "time": providerTime, "jisu": jisu, "cvolume": "1", "volume": volume, "value": "20",
	}
}

func n16c1aCollector(t *testing.T, now time.Time, limits ...int64) *indexObservationCollector {
	t.Helper()
	c := newIndexObservationCollector(t.TempDir(), func() time.Time { return now }, "n16c1a-boot", limits...)
	t.Cleanup(c.close)
	c.BeginGeneration(0, 1)
	c.PrepareRegistration(0, 1, Sub{TrCd: indexObservationTR, TrKey: "001"})
	return c
}

func n16c1aTicks(t *testing.T, c *indexObservationCollector) []indexObservationTick {
	t.Helper()
	health := c.Health([]string{"001"})
	records, ok := health["observations"].([]indexObservationTick)
	if !ok {
		t.Fatalf("unexpected records: %#v", health["observations"])
	}
	return records
}

func n16c1aGapsOnDisk(t *testing.T, dir string) []indexObservationGap {
	t.Helper()
	file, err := os.Open(filepath.Join(dir, "gaps-v1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var gaps []indexObservationGap
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var gap indexObservationGap
		if err := json.Unmarshal(scanner.Bytes(), &gap); err != nil {
			t.Fatal(err)
		}
		gaps = append(gaps, gap)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return gaps
}

func n16c1aHasGapReason(gaps []indexObservationGap, reasons ...string) bool {
	for _, gap := range gaps {
		for _, reason := range reasons {
			if gap.Reason == reason {
				return true
			}
		}
	}
	return false
}

func TestN16C1A_PreAndPostRegistrationFramesRemainDistinct(t *testing.T) {
	now := time.Date(2026, 9, 21, 9, 0, 0, 1, kstZone)
	c := n16c1aCollector(t, now)
	header, body := n16c1aFrame("001", "090000", "2600.10", "10")
	if !c.RecordFrame(1, header, body, n16c1aSession("20260921"), now) {
		t.Fatal("pre-ACK frame was not recorded")
	}
	c.MarkSubscriptionResult(1, "001", registerOK, "", now.Add(time.Millisecond))
	if !c.RecordFrame(1, header, body, n16c1aSession("20260921"), now.Add(2*time.Millisecond)) {
		t.Fatal("post-ACK frame was not recorded")
	}
	records := n16c1aTicks(t, c)
	if len(records) != 2 || records[0].RegistrationConfirmedBefore || records[0].FirstFrameAfterRegistration || !records[1].RegistrationConfirmedBefore || !records[1].FirstFrameAfterRegistration {
		t.Fatalf("registration boundary collapsed: %#v", records)
	}
	if records[0].FirstEligibleAfterJobActivation || !records[1].FirstEligibleAfterJobActivation {
		t.Fatalf("job eligibility and registration first frame were not separate: %#v", records)
	}
}

func TestN16C1A_DisconnectGapSurvivesResumption(t *testing.T) {
	now := time.Date(2026, 9, 21, 9, 0, 0, 0, kstZone)
	c := n16c1aCollector(t, now)
	header, body := n16c1aFrame("001", "090000", "2600.10", "10")
	c.MarkSubscriptionResult(1, "001", registerOK, "", now)
	c.RecordFrame(1, header, body, n16c1aSession("20260921"), now)
	c.EndGeneration(0, 1, "read_error", now.Add(time.Second))
	c.BeginGeneration(0, 2)
	c.PrepareRegistration(0, 2, Sub{TrCd: indexObservationTR, TrKey: "001"})
	c.MarkSubscriptionResult(2, "001", registerOK, "", now.Add(2*time.Second))
	c.RecordFrame(2, header, body, n16c1aSession("20260921"), now.Add(3*time.Second))
	c.RecordFrame(2, header, body, n16c1aSession("20260921"), now.Add(4*time.Second))
	health := c.Health([]string{"001"})
	gaps := health["observation_gaps"].([]indexObservationGap)
	found := false
	for _, gap := range gaps {
		if gap.Reason == "read_error" && gap.EndedAtMS != nil {
			found = true
		}
	}
	if !found {
		t.Fatalf("closed reconnect gap disappeared after resumption: %#v", gaps)
	}
}

func TestN16C1A_ProcessRestartRestoresAnchorAndPersistsGap(t *testing.T) {
	dir := t.TempDir()
	firstAt := time.Date(2026, 9, 21, 9, 0, 0, 0, kstZone)
	first := newIndexObservationCollector(dir, func() time.Time { return firstAt }, "n16c1a-first")
	first.BeginGeneration(0, 1)
	first.PrepareRegistration(0, 1, Sub{TrCd: indexObservationTR, TrKey: "001"})
	first.MarkSubscriptionResult(1, "001", registerOK, "", firstAt)
	header, body := n16c1aFrame("001", "090000", "2600.10", "10")
	first.RecordFrame(1, header, body, n16c1aSession("20260921"), firstAt)
	first.close()

	restartedAt := firstAt.Add(time.Minute)
	second := newIndexObservationCollector(dir, func() time.Time { return restartedAt }, "n16c1a-second")
	health := second.Health([]string{"001"})
	gaps := health["observation_gaps"].([]indexObservationGap)
	found := false
	for _, gap := range gaps {
		if gap.Reason == "process_restart" && gap.StartedAtMS == firstAt.UnixMilli() && gap.EndedAtMS != nil && *gap.EndedAtMS == restartedAt.UnixMilli() {
			found = true
		}
	}
	second.close()
	if !found {
		t.Fatalf("process restart lost durable anchor or gap: %#v", gaps)
	}

	gapFile, err := os.Open(filepath.Join(dir, "gaps-v1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer gapFile.Close()
	scanner := bufio.NewScanner(gapFile)
	persisted := false
	for scanner.Scan() {
		var gap indexObservationGap
		if json.Unmarshal(scanner.Bytes(), &gap) == nil && gap.Reason == "process_restart" {
			persisted = true
		}
	}
	if !persisted {
		t.Fatal("process restart gap was visible but not durable")
	}
}

func TestN16C1A_RecoveredGapReachesConsumerAfterRestart(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 9, 21, 9, 0, 0, 0, kstZone)
	first := newIndexObservationCollector(dir, func() time.Time { return now }, "n16c1a-first")
	first.BeginGeneration(0, 1)
	first.PrepareRegistration(0, 1, Sub{TrCd: indexObservationTR, TrKey: "001"})
	first.MarkSubscriptionResult(1, "001", registerOK, "", now)
	header, body := n16c1aFrame("001", "090000", "2600.10", "10")
	first.RecordFrame(1, header, body, n16c1aSession("20260921"), now)
	first.EndGeneration(0, 1, "read_error", now.Add(time.Second))
	first.BeginGeneration(0, 2)
	first.PrepareRegistration(0, 2, Sub{TrCd: indexObservationTR, TrKey: "001"})
	first.MarkSubscriptionResult(2, "001", registerOK, "", now.Add(2*time.Second))
	first.RecordFrame(2, header, body, n16c1aSession("20260921"), now.Add(3*time.Second))
	first.close()
	if gaps := n16c1aGapsOnDisk(t, dir); !n16c1aHasGapReason(gaps, "read_error") {
		t.Fatalf("fixture did not persist the closed gap: %#v", gaps)
	}

	restarted := newIndexObservationCollector(dir, func() time.Time { return now.Add(time.Minute) }, "n16c1a-restarted")
	defer restarted.close()
	gaps := restarted.Health([]string{"001"})["observation_gaps"].([]indexObservationGap)
	if !n16c1aHasGapReason(gaps, "read_error") {
		t.Fatalf("durable gap disappeared from the consumer after restart: %#v", gaps)
	}
}

func TestN16C1A_GapRetentionPreservesLossAfterRestart(t *testing.T) {
	for _, tc := range []struct {
		name       string
		gapRecords int64
		gapBytes   int64
	}{
		{name: "record_cap", gapRecords: 2, gapBytes: 1 << 20},
		{name: "byte_cap", gapRecords: 100, gapBytes: 700},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			now := time.Date(2026, 9, 21, 9, 0, 0, 0, kstZone)
			collector := newIndexObservationCollector(dir, func() time.Time { return now }, "n16c1a-cap", 2, 1<<20, tc.gapRecords, tc.gapBytes)
			collector.BeginGeneration(0, 1)
			collector.PrepareRegistration(0, 1, Sub{TrCd: indexObservationTR, TrKey: "001"})
			collector.MarkSubscriptionResult(1, "001", registerOK, "", now)
			header, body := n16c1aFrame("001", "090000", "2600.10", "10")
			for i := 0; i < 5; i++ {
				collector.RecordFrame(1, header, body, n16c1aSession("20260921"), now.Add(time.Duration(i)*time.Millisecond))
			}
			for i := 0; i < 8; i++ {
				ended := now.Add(time.Duration(i+1) * time.Second).UnixMilli()
				gap := indexObservationGap{
					Classification: "index", Upcode: "001", StartedAtMS: ended - 1, EndedAtMS: &ended,
					Reason: "read_error", Binding: indexObservationBinding{ProcessBootID: "n16c1a-cap", SocketGeneration: 1, RegistrationRevision: 1},
				}
				if !collector.journal.enqueue("gap", gap) {
					t.Fatal("fixture unexpectedly saturated the journal queue")
				}
			}
			collector.close()

			restarted := newIndexObservationCollector(dir, func() time.Time { return now.Add(time.Minute) }, "n16c1a-restarted", 100, 1<<20, tc.gapRecords, tc.gapBytes)
			health := restarted.Health([]string{"001"})
			restarted.close()
			gaps := health["observation_gaps"].([]indexObservationGap)
			if !n16c1aHasGapReason(gaps, "retention_limit") || !n16c1aHasGapReason(gaps, "gap_history_truncated") {
				t.Fatalf("gap retention erased its own loss history after restart: %#v", gaps)
			}
			if health["observation_dropped_records"].(uint64) == 0 {
				t.Fatalf("durable loss count reset after restart: %#v", health)
			}
			for _, gap := range gaps {
				if (gap.Reason == "retention_limit" || gap.Reason == "gap_history_truncated") && gap.LostRecords == 0 {
					t.Fatalf("loss summary omitted the discarded record count: %#v", gap)
				}
			}
			if info, err := os.Stat(filepath.Join(dir, "gaps-v1.jsonl")); err != nil {
				t.Fatal(err)
			} else if info.Size() > tc.gapBytes {
				t.Fatalf("gap byte cap exceeded: got=%d cap=%d", info.Size(), tc.gapBytes)
			}
		})
	}
}

func TestN16C1A_QueueLossSurvivesRecoveryAndRestart(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 9, 21, 9, 0, 0, 0, kstZone)
	collector := newIndexObservationCollector(dir, func() time.Time { return now }, "n16c1a-queue")
	collector.BeginGeneration(0, 1)
	collector.PrepareRegistration(0, 1, Sub{TrCd: indexObservationTR, TrKey: "001"})
	collector.MarkSubscriptionResult(1, "001", registerOK, "", now)
	header, body := n16c1aFrame("001", "090000", "2600.10", "10")
	collector.RecordFrame(1, header, body, n16c1aSession("20260921"), now)
	collector.journal.close()

	stalled := &indexObservationJournal{
		events:     make(chan indexObservationJournalEvent, 1),
		lossEvents: make(chan indexObservationLossRequest, 1),
		lossDone:   make(chan struct{}),
		ticks:      collector.journal.ticks,
		gaps:       collector.journal.gaps,
		lossPath:   filepath.Join(dir, "loss-summary-v1.json"),
	}
	stalled.errorValue.Store("")
	go stalled.runLossAccounting()
	stalled.events <- indexObservationJournalEvent{kind: "tick"}
	collector.journal = stalled
	collector.RecordFrame(1, header, body, n16c1aSession("20260921"), now.Add(time.Second))
	if stalled.dropped.Load() != 1 {
		t.Fatal("fixture did not saturate the journal queue")
	}
	close(stalled.lossEvents)
	<-stalled.lossDone

	recovered, err := newIndexObservationJournal(dir, 100, 1<<20, 100, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	collector.journal = recovered
	collector.RecordFrame(1, header, body, n16c1aSession("20260921"), now.Add(2*time.Second))
	collector.close()

	restarted := newIndexObservationCollector(dir, func() time.Time { return now.Add(time.Minute) }, "n16c1a-restarted")
	defer restarted.close()
	health := restarted.Health([]string{"001"})
	gaps := health["observation_gaps"].([]indexObservationGap)
	if !n16c1aHasGapReason(gaps, "journal_queue_full") {
		t.Fatalf("queue loss disappeared after journal recovery and process restart: %#v", gaps)
	}
	if health["observation_dropped_records"].(uint64) == 0 {
		t.Fatalf("queue loss count reset after restart: %#v", health)
	}
	for _, gap := range gaps {
		if gap.Reason == "journal_queue_full" && gap.LostRecords == 0 {
			t.Fatalf("queue loss summary omitted the discarded record count: %#v", gap)
		}
	}
}

func TestN16C1A_CollectorFailureDoesNotStopExistingFeedPaths(t *testing.T) {
	dir := t.TempDir()
	blockedPath := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(blockedPath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := newIndexObservationCollector(blockedPath, time.Now, "n16c1a-failed")
	defer c.close()
	c.MarkRegistrationWriteError("001", "synthetic_failure")
	if got := feedHealthStatus(true, feedCounters{shards: 1, connected: 1}); got != "ok" {
		t.Fatalf("index sidecar failure changed existing feed health: %s", got)
	}
	shard := NewShard(0, Config{Subscribe: []string{"trade"}, FeedMode: "krx", RegisterIntervalM: 25}, "token", []Symbol{{Shcode: "005930", Market: "kospi"}}, nil, func() string { return "본장" }, true)
	shard.indexObservations = c
	registrations := shard.registrations()
	accounts := len(lsAccountTROrder)
	if len(registrations) != accounts+5 || registrations[0] != (Sub{TrCd: "SC1"}) ||
		registrations[1] != (Sub{TrCd: "AS1"}) || registrations[accounts] != (Sub{TrCd: "S3_", TrKey: "005930"}) {
		t.Fatalf("existing registration path was replaced: %#v", registrations)
	}
}

func TestN16C1A_CollectorFailureIsObservable(t *testing.T) {
	dir := t.TempDir()
	blockedPath := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(blockedPath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := newIndexObservationCollector(blockedPath, time.Now, "n16c1a-failed")
	defer c.close()
	health := c.Health([]string{"001"})
	if health["observation_status"] != "degraded" || health["observation_last_error_class"] != "journal_open_failed" || health["observation_failures"].(uint64) == 0 {
		t.Fatalf("collector failed silently: %#v", health)
	}
}

func TestN16C1A_TimeRegressionAndVolumeDecreaseAreContamination(t *testing.T) {
	now := time.Date(2026, 9, 21, 10, 0, 0, 0, kstZone)
	c := n16c1aCollector(t, now)
	c.MarkSubscriptionResult(1, "001", registerOK, "", now)
	header, first := n16c1aFrame("001", "100000", "2600.10", "100")
	c.RecordFrame(1, header, first, n16c1aSession("20260921"), now)
	_, regressed := n16c1aFrame("001", "095959", "2600.20", "99")
	c.RecordFrame(1, header, regressed, n16c1aSession("20260921"), now.Add(time.Second))
	records := n16c1aTicks(t, c)
	last := records[len(records)-1]
	joined := strings.Join(last.ContaminationReasons, ",")
	if !last.Contaminated || !strings.Contains(joined, "provider_time_regressed") || !strings.Contains(joined, "volume_decreased") || last.FreshnessVerdict != "not_evaluated" {
		t.Fatalf("contamination was promoted or lost: %#v", last)
	}
}

func TestN16C1A_MidnightUsesConfirmedKoreanTradingDate(t *testing.T) {
	received := time.Date(2026, 9, 21, 15, 0, 0, 1, time.UTC) // 2026-09-22 00:00:00.000000001 KST
	c := n16c1aCollector(t, received)
	c.MarkSubscriptionResult(1, "001", registerOK, "", received)
	header, body := n16c1aFrame("001", "000000", "2600.10", "10")
	c.RecordFrame(1, header, body, n16c1aSession("20260922"), received)
	record := n16c1aTicks(t, c)[0]
	want, _ := providerAtKST("20260922", "000000")
	if record.TradingDate == nil || *record.TradingDate != "20260922" || record.ProviderAtKSTMS == nil || *record.ProviderAtKSTMS != want || record.ProviderTimeDistanceMS == nil || *record.ProviderTimeDistanceMS != 1 {
		t.Fatalf("UTC date leaked into provider combination: %#v", record)
	}
}

func TestN16C1A_RetentionDropsOldestAndPersistsLossGap(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 9, 21, 9, 0, 0, 0, kstZone)
	c := newIndexObservationCollector(dir, func() time.Time { return now }, "n16c1a-retention", 2, 1<<20, 100, 1<<20)
	c.BeginGeneration(0, 1)
	c.PrepareRegistration(0, 1, Sub{TrCd: indexObservationTR, TrKey: "001"})
	c.MarkSubscriptionResult(1, "001", registerOK, "", now)
	header, body := n16c1aFrame("001", "090000", "2600.10", "10")
	for i := 0; i < 5; i++ {
		body["time"] = "09000" + string(rune('0'+i))
		body["volume"] = 10 + i
		c.RecordFrame(1, header, body, n16c1aSession("20260921"), now.Add(time.Duration(i)*time.Second))
	}
	c.close()
	countLines := func(path string) int {
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		scanner := bufio.NewScanner(file)
		count := 0
		for scanner.Scan() {
			count++
		}
		if err := scanner.Err(); err != nil {
			t.Fatal(err)
		}
		return count
	}
	if count := countLines(filepath.Join(dir, "ticks-v1.jsonl")); count > 2 {
		t.Fatalf("tick retention cap exceeded: %d", count)
	}
	gapFile, err := os.Open(filepath.Join(dir, "gaps-v1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer gapFile.Close()
	scanner := bufio.NewScanner(gapFile)
	found := false
	for scanner.Scan() {
		var gap indexObservationGap
		if json.Unmarshal(scanner.Bytes(), &gap) == nil && gap.Reason == "retention_limit" {
			found = true
		}
	}
	if !found {
		t.Fatal("oldest records were dropped without a durable retention gap")
	}
}

func n16c1aManualJournal(t *testing.T, dir string, tickLimit int, startLossWorker ...bool) *indexObservationJournal {
	t.Helper()
	ticks, err := openIndexObservationJournalFile(filepath.Join(dir, "ticks-v1.jsonl"), tickLimit, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	gaps, err := openIndexObservationJournalFile(filepath.Join(dir, "gaps-v1.jsonl"), 100, 1<<20)
	if err != nil {
		_ = ticks.file.Close()
		t.Fatal(err)
	}
	j := &indexObservationJournal{
		events:     make(chan indexObservationJournalEvent, 1),
		done:       make(chan struct{}),
		lossEvents: make(chan indexObservationLossRequest, 1),
		lossDone:   make(chan struct{}),
		ticks:      ticks,
		gaps:       gaps,
		lossPath:   filepath.Join(dir, "loss-summary-v1.json"),
	}
	j.errorValue.Store("")
	j.publishLossSnapshotOwned()
	if len(startLossWorker) == 0 || startLossWorker[0] {
		go j.runLossAccounting()
	}
	return j
}

func n16c1aJournalTick(receivedAtMS int64) indexObservationTick {
	return indexObservationTick{
		Classification: "index",
		Upcode:         "001",
		ReceivedAtMS:   receivedAtMS,
		Binding: indexObservationBinding{
			ProcessBootID:        "n16c1a-repair",
			SocketGeneration:     1,
			RegistrationRevision: 1,
		},
	}
}

func TestN16C1A_CompactionSummaryFailureKeepsRawEvidenceAndRetries(t *testing.T) {
	dir := t.TempDir()
	j := n16c1aManualJournal(t, dir, 2)
	if err := os.Mkdir(j.lossPath, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, receivedAtMS := range []int64{1000, 2000} {
		if err := j.append(&j.ticks, n16c1aJournalTick(receivedAtMS)); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.append(&j.ticks, n16c1aJournalTick(3000)); err == nil {
		t.Fatal("summary destination did not fail")
	}
	if records, _, err := countJSONLLines(j.ticks.path); err != nil {
		t.Fatal(err)
	} else if records != 3 {
		t.Fatalf("raw evidence was removed before its replacement summary became durable: records=%d", records)
	}
	close(j.lossEvents)
	<-j.lossDone
	_ = j.ticks.file.Close()
	_ = j.gaps.file.Close()
}

func TestN16C1A_CompactionSummaryFailureRetriesAfterRecovery(t *testing.T) {
	dir := t.TempDir()
	j := n16c1aManualJournal(t, dir, 2)
	if err := os.Mkdir(j.lossPath, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, receivedAtMS := range []int64{1000, 2000, 3000} {
		_ = j.append(&j.ticks, n16c1aJournalTick(receivedAtMS))
	}
	if err := os.Remove(j.lossPath); err != nil {
		t.Fatal(err)
	}
	if err := j.append(&j.ticks, n16c1aJournalTick(4000)); err != nil {
		t.Fatal(err)
	}
	go j.run()
	j.close()

	restarted := newIndexObservationCollector(dir, func() time.Time { return time.UnixMilli(5000) }, "n16c1a-restarted")
	health := restarted.Health([]string{"001"})
	restarted.close()
	if health["observation_dropped_records"].(uint64) < 2 {
		t.Fatalf("raw evidence was not retried after summary storage recovered: %#v", health)
	}
}

func TestN16C1A_CrashAfterSummaryBeforeRawRemovalRecoversOnce(t *testing.T) {
	if dir := os.Getenv("N16C1AC_CRASH_DIR"); dir != "" {
		j := n16c1aManualJournal(t, dir, 2)
		j.beforeCompactionCommit = func() { os.Exit(86) }
		for _, receivedAtMS := range []int64{1000, 2000, 3000} {
			if err := j.append(&j.ticks, n16c1aJournalTick(receivedAtMS)); err != nil {
				t.Fatal(err)
			}
		}
		t.Fatal("crash injection did not run")
	}

	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestN16C1A_CrashAfterSummaryBeforeRawRemovalRecoversOnce$", "-test.v")
	cmd.Env = append(os.Environ(), "N16C1AC_CRASH_DIR="+dir)
	if output, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("child did not stop at the compaction boundary: %s", output)
	} else if exitError, ok := err.(*exec.ExitError); !ok || exitError.ExitCode() != 86 {
		t.Fatalf("unexpected child result: err=%v output=%s", err, output)
	}
	if records, _, err := countJSONLLines(filepath.Join(dir, "ticks-v1.jsonl")); err != nil {
		t.Fatal(err)
	} else if records != 3 {
		t.Fatalf("raw evidence changed before the crash boundary: records=%d", records)
	}

	restarted, err := newIndexObservationJournal(dir, 2, 1<<20, 100, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	for _, receivedAtMS := range []int64{4000, 5000} {
		if err := restarted.append(&restarted.ticks, n16c1aJournalTick(receivedAtMS)); err != nil {
			t.Fatal(err)
		}
	}
	restarted.close()
	_, dropped, pending, err := loadIndexObservationLossLedgerState(filepath.Join(dir, "loss-summary-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if pending != nil || dropped != 4 {
		t.Fatalf("restart did not finish the pending compaction exactly once: dropped=%d pending=%#v", dropped, pending)
	}
}

func TestN16C1A_LossQueueSaturationFallsBackToDurableFixedCounter(t *testing.T) {
	dir := t.TempDir()
	j := n16c1aManualJournal(t, dir, 100, false)
	j.events <- indexObservationJournalEvent{kind: "tick", data: n16c1aJournalTick(1)}
	queuedGap, _ := journalQueueLoss("tick", n16c1aJournalTick(1000))
	j.lossEvents <- indexObservationLossRequest{gap: queuedGap, lost: 1}
	if j.enqueue("tick", n16c1aJournalTick(2000)) {
		t.Fatal("primary journal queue was not full")
	}
	if j.enqueue("tick", n16c1aJournalTick(3000)) {
		t.Fatal("primary journal queue was not full")
	}
	if summary, ok := j.fallbackLoss[0].load(); !ok || summary.Count != 2 || summary.StartedAtMS != 2000 || summary.EndedAtMS != 3000 {
		t.Fatalf("full accounting queue did not publish one fixed fallback summary: %#v", summary)
	}

	allocationProbe := &indexObservationJournal{}
	gap, _ := journalQueueLoss("tick", n16c1aJournalTick(4000))
	if allocations := testing.AllocsPerRun(1000, func() { allocationProbe.addFallbackLoss(gap) }); allocations != 0 {
		t.Fatalf("fixed fallback counter allocated on the hot path: %f", allocations)
	}
	queued := any(n16c1aJournalTick(4000))
	if allocations := testing.AllocsPerRun(1000, func() { allocationProbe.enqueue("tick", queued) }); allocations != 1 {
		t.Fatalf("saturated enqueue allocation contract changed: got=%f want=1", allocations)
	}

	go j.runLossAccounting()
	deadline := time.Now().Add(testWaitLimit(t))
	for time.Now().Before(deadline) {
		if published := j.publishedLoss.Load(); published != nil && published.DroppedRecords == 3 && !published.Dirty {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if published := j.publishedLoss.Load(); published == nil || published.DroppedRecords != 3 || published.Dirty {
		t.Fatalf("worker did not publish and confirm the queued and fixed summaries: %#v", published)
	}
	close(j.lossEvents)
	<-j.lossDone
	_ = j.ticks.file.Close()
	_ = j.gaps.file.Close()
	losses, dropped, err := loadIndexObservationLossLedger(j.lossPath)
	if err != nil {
		t.Fatal(err)
	}
	summary := losses["001\x00journal_queue_full"]
	if dropped != 3 || summary.LostRecords != 3 {
		t.Fatalf("fallback counter did not reach the durable summary: dropped=%d summary=%#v", dropped, summary)
	}
}

func TestN16C1A_FallbackSummaryPublishesCountRangeAndSourceTogether(t *testing.T) {
	j := n16c1aManualJournal(t, t.TempDir(), 100, false)
	beforePublication := j.publishedLoss.Load()
	first := indexObservationGap{
		Classification: "index", Upcode: "001", StartedAtMS: 9000, Reason: "journal_queue_full",
		Binding: indexObservationBinding{ProcessBootID: "boot-source", ShardID: 0, SocketGeneration: 7, RegistrationRevision: 11},
	}
	firstEnd := int64(9000)
	first.EndedAtMS = &firstEnd
	second := first
	second.StartedAtMS = 9100
	secondEnd := int64(9100)
	second.EndedAtMS = &secondEnd
	second.Binding.SocketGeneration = 8
	second.Binding.RegistrationRevision = 12

	j.addFallbackLoss(first)
	j.addFallbackLoss(second)
	summary, ok := j.fallbackLoss[0].load()
	if !ok || summary.Count != 2 || summary.StartedAtMS != 9000 || summary.EndedAtMS != 9100 ||
		summary.Binding.SocketGeneration != 7 || summary.EndBinding.SocketGeneration != 8 || summary.Binding.ProcessBootID == "" {
		t.Fatalf("count, range, and source were not one published summary: %#v", summary)
	}

	go j.runLossAccounting()
	close(j.lossEvents)
	<-j.lossDone
	afterPublication := j.publishedLoss.Load()
	if beforePublication == afterPublication || afterPublication == nil || afterPublication.DroppedRecords != 2 {
		t.Fatalf("worker did not replace the immutable public snapshot atomically: before=%p after=%p", beforePublication, afterPublication)
	}
	_ = j.ticks.file.Close()
	_ = j.gaps.file.Close()
	losses, dropped, err := loadIndexObservationLossLedger(j.lossPath)
	if err != nil {
		t.Fatal(err)
	}
	gap := losses["001\x00journal_queue_full"]
	if dropped != 2 || gap.Binding.SocketGeneration != 7 || gap.EndBinding == nil || gap.EndBinding.SocketGeneration != 8 {
		t.Fatalf("durable summary lost its source range: dropped=%d gap=%#v", dropped, gap)
	}
}

func n16c1aQueueLossGap(t *testing.T, receivedAtMS int64, generation uint64) indexObservationGap {
	t.Helper()
	tick := n16c1aJournalTick(receivedAtMS)
	tick.Binding.SocketGeneration = generation
	tick.Binding.RegistrationRevision = generation
	gap, ok := journalQueueLoss("tick", tick)
	if !ok {
		t.Fatal("tick did not produce a queue-loss summary")
	}
	return gap
}

func n16c1aWaitForDurableLosses(t *testing.T, j *indexObservationJournal, want uint64) {
	t.Helper()
	deadline := time.Now().Add(testWaitLimit(t))
	for time.Now().Before(deadline) {
		published := j.publishedLoss.Load()
		if published != nil && published.DroppedRecords == want && published.DurableRecords == want && !published.Dirty {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("loss summary did not become durable: want=%d published=%#v", want, j.publishedLoss.Load())
}

func n16c1aPersistQueueFallbackOrder(t *testing.T, fallbackFirst bool, queueAtMS, fallbackAtMS int64) indexObservationGap {
	t.Helper()
	j := n16c1aManualJournal(t, t.TempDir(), 100)
	queueGap := n16c1aQueueLossGap(t, queueAtMS, 1)
	fallbackGap := n16c1aQueueLossGap(t, fallbackAtMS, 2)

	stageQueue := func() {
		ack := make(chan error, 1)
		j.lossEvents <- indexObservationLossRequest{gap: queueGap, lost: 1, ack: ack}
		if err := <-ack; err != nil {
			t.Fatal(err)
		}
	}
	stageFallback := func() {
		j.addFallbackLoss(fallbackGap)
	}
	if fallbackFirst {
		stageFallback()
		n16c1aWaitForDurableLosses(t, j, 1)
		stageQueue()
	} else {
		stageQueue()
		n16c1aWaitForDurableLosses(t, j, 1)
		stageFallback()
	}
	n16c1aWaitForDurableLosses(t, j, 2)
	close(j.lossEvents)
	<-j.lossDone
	_ = j.ticks.file.Close()
	_ = j.gaps.file.Close()

	losses, dropped, err := loadIndexObservationLossLedger(j.lossPath)
	if err != nil {
		t.Fatal(err)
	}
	if dropped != 2 {
		t.Fatalf("unexpected durable loss count: got=%d", dropped)
	}
	return losses["001\x00journal_queue_full"]
}

func TestN16C1A_QueueAndFallbackMergeOrderKeepsEndBinding(t *testing.T) {
	var crossLanguageJSON []byte
	for _, times := range [][2]int64{{9000, 9100}, {9000, 9000}} {
		queueFirst := n16c1aPersistQueueFallbackOrder(t, false, times[0], times[1])
		fallbackFirst := n16c1aPersistQueueFallbackOrder(t, true, times[0], times[1])
		queueFirstJSON, err := json.Marshal(queueFirst)
		if err != nil {
			t.Fatal(err)
		}
		fallbackFirstJSON, err := json.Marshal(fallbackFirst)
		if err != nil {
			t.Fatal(err)
		}
		if string(queueFirstJSON) != string(fallbackFirstJSON) {
			t.Fatalf("queue/fallback merge depends on arrival order at %v:\nqueue-first=%s\nfallback-first=%s", times, queueFirstJSON, fallbackFirstJSON)
		}
		if queueFirst.LostRecords != 2 || queueFirst.Binding.SocketGeneration != 1 ||
			queueFirst.EndBinding == nil || queueFirst.EndBinding.SocketGeneration != 2 {
			t.Fatalf("durable merge lost its source range at %v: %s", times, queueFirstJSON)
		}
		if times[0] != times[1] {
			crossLanguageJSON = queueFirstJSON
		}
	}
	if outputPath := os.Getenv("N16C1A_GO_GAP_OUTPUT"); outputPath != "" {
		if err := os.WriteFile(outputPath, append(crossLanguageJSON, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestN16C1A_ActualFallbackFixtureKeepsSourceForRustConsumer(t *testing.T) {
	j := n16c1aManualJournal(t, t.TempDir(), 100, false)
	for _, receivedAtMS := range []int64{1789948800000, 1789948801000} {
		gap, ok := journalQueueLoss("tick", n16c1aJournalTick(receivedAtMS))
		if !ok {
			t.Fatal("tick did not produce a fallback loss summary")
		}
		j.addFallbackLoss(gap)
	}
	go j.runLossAccounting()
	close(j.lossEvents)
	<-j.lossDone
	_ = j.ticks.file.Close()
	_ = j.gaps.file.Close()
	losses, _, err := loadIndexObservationLossLedger(j.lossPath)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := json.Marshal(losses["001\x00journal_queue_full"])
	if err != nil {
		t.Fatal(err)
	}
	fixturePath := filepath.Join("..", "contracts", "index-observation-fallback-gap-v1.fixture.json")
	want, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(actual)) != strings.TrimSpace(string(want)) {
		t.Fatalf("checked-in Rust fixture is not the actual Go fallback output:\nactual=%s\nwant=%s", actual, want)
	}
}

func TestN16C1A_AbruptExitPublishesConservativeMemoryUncertainty(t *testing.T) {
	if dir := os.Getenv("N16C1AD_UNCLEAN_DIR"); dir != "" {
		started := time.UnixMilli(1000)
		_ = newIndexObservationCollectorStartedAt(dir, func() time.Time { return started }, "unclean-boot", started)
		os.Exit(86)
	}

	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestN16C1A_AbruptExitPublishesConservativeMemoryUncertainty$", "-test.v")
	cmd.Env = append(os.Environ(), "N16C1AD_UNCLEAN_DIR="+dir)
	if output, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("child did not terminate abruptly: %s", output)
	} else if exitError, ok := err.(*exec.ExitError); !ok || exitError.ExitCode() != 86 {
		t.Fatalf("unexpected child result: err=%v output=%s", err, output)
	}

	started := time.UnixMilli(5000)
	restarted := newIndexObservationCollectorStartedAt(dir, func() time.Time { return started }, "restarted-boot", started)
	health := restarted.Health([]string{"001"})
	restarted.close()
	gaps := health["observation_gaps"].([]indexObservationGap)
	found := false
	for _, gap := range gaps {
		if gap.Reason != "unconfirmed_process_memory" {
			continue
		}
		found = gap.StartedAtMS == 1000 && gap.EndedAtMS != nil && *gap.EndedAtMS == 5000 &&
			gap.Binding.ProcessBootID == "unclean-boot" && gap.EndBinding != nil && gap.EndBinding.ProcessBootID == "restarted-boot"
	}
	if !found {
		t.Fatalf("unclean process interval was not conservatively marked: %#v", gaps)
	}
}

func TestN16C1A_AsyncLossSummaryFailureRetriesAfterRecovery(t *testing.T) {
	dir := t.TempDir()
	j := n16c1aManualJournal(t, dir, 100)
	j.events <- indexObservationJournalEvent{kind: "tick", data: n16c1aJournalTick(1)}
	if err := os.Mkdir(j.lossPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if j.enqueue("tick", n16c1aJournalTick(1000)) {
		t.Fatal("primary journal queue was not full")
	}
	deadline := time.Now().Add(testWaitLimit(t))
	for j.errorClass() != "loss_summary_write_failed" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if j.errorClass() != "loss_summary_write_failed" {
		t.Fatal("temporary summary write failure was not reached")
	}
	if err := os.Remove(j.lossPath); err != nil {
		t.Fatal(err)
	}
	if err := j.append(&j.ticks, n16c1aJournalTick(2000)); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(testWaitLimit(t))
	for time.Now().Before(deadline) {
		_, durable, err := loadIndexObservationLossLedger(j.lossPath)
		if err == nil && durable == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, durable, err := loadIndexObservationLossLedger(j.lossPath); err != nil || durable != 1 {
		t.Fatalf("running worker did not retry after persistence recovered: durable=%d err=%v", durable, err)
	}
	close(j.lossEvents)
	<-j.lossDone
	_ = j.ticks.file.Close()
	_ = j.gaps.file.Close()

	restarted := newIndexObservationCollector(dir, func() time.Time { return time.UnixMilli(3000) }, "n16c1a-restarted")
	health := restarted.Health([]string{"001"})
	restarted.close()
	if health["observation_dropped_records"].(uint64) != 1 {
		t.Fatalf("temporary async summary failure was not retried before restart: %#v", health)
	}
}

func TestN16C1A_StalledLossAccountingDoesNotStopSharedTrade(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 9, 21, 9, 0, 0, 0, kstZone)
	c := newIndexObservationCollector(dir, func() time.Time { return now }, "n16c1a-isolation")
	c.BeginGeneration(0, 1)
	c.PrepareRegistration(0, 1, Sub{TrCd: indexObservationTR, TrKey: "001"})
	c.MarkSubscriptionResult(1, "001", registerOK, "", now)
	header, body := n16c1aFrame("001", "090000", "2600.10", "10")
	c.RecordFrame(1, header, body, n16c1aSession("20260921"), now)
	c.journal.close()

	stalled := n16c1aManualJournal(t, dir, 100)
	stalled.events <- indexObservationJournalEvent{kind: "tick", data: n16c1aJournalTick(1000)}
	c.journal = stalled
	persistenceEntered := make(chan struct{})
	persistenceRelease := make(chan struct{})
	var persistenceOnce sync.Once
	stalled.beforeLossPersistence = func() {
		persistenceOnce.Do(func() { close(persistenceEntered) })
		<-persistenceRelease
	}
	if stalled.enqueue("tick", n16c1aJournalTick(1000)) {
		t.Fatal("primary journal queue was not full")
	}
	select {
	case <-persistenceEntered:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("persistence worker did not reach the blocking fixture")
	}
	healthDone := make(chan struct{})
	go func() {
		defer close(healthDone)
		_ = c.Health([]string{"001"})
	}()
	select {
	case <-healthDone:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("health query waited for persistence")
	}

	store := observationTestStore()
	bus, hook := observationTestBus(t, store)
	generation := store.BeginGeneration(0)
	symbol := Symbol{Shcode: "005930", Market: "kospi"}
	ref := store.PrepareRegistration(0, generation, Sub{TrCd: "US3", TrKey: "U005930   "}, "unified", []Symbol{symbol})[0]
	store.MarkWriteStarted([]observationRef{ref})
	shard := NewShard(0, Config{Subscribe: []string{"trade"}, FeedMode: "unified"}, "fixture", []Symbol{symbol}, bus, func() string { return "본장" }, true)
	shard.indexObservations = c
	shard.domesticSession = func() SessionState { return n16c1aSession("20260921") }
	client, peer := observationPair(t)
	done := make(chan error, 1)
	go func() { done <- shard.receive(context.Background(), client, generation) }()

	indexHeader, indexBody := n16c1aFrame("001", "090001", "2600.10", "10")
	if err := peer.WriteJSON(map[string]any{"header": indexHeader, "body": indexBody}); err != nil {
		t.Fatal(err)
	}
	if err := peer.WriteJSON(observationFixture(t, "US3").Response); err != nil {
		t.Fatal(err)
	}
	// The loss writer stays stalled until persistenceRelease below, so a trade
	// tick that arrives at all went through while it was stalled; a blocked
	// path never ticks and is caught at the test deadline (no fixed sleep).
	for deadline := time.Now().Add(testWaitLimit(t)); shard.ticks.Load() == 0 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	tradeTicksWhileStalled := shard.ticks.Load()
	close(persistenceRelease)
	close(stalled.lossEvents)
	<-stalled.lossDone
	_ = peer.Close()
	select {
	case <-done:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("shared receive loop did not finish after releasing the loss writer")
	}
	fact := observationRecordCopy(t, store, ref)
	_ = stalled.ticks.file.Close()
	_ = stalled.gaps.file.Close()
	publishedChannels := make([]string, 0, len(hook.published))
	for _, publication := range hook.published {
		channel, _, _ := strings.Cut(publication, "|")
		publishedChannels = append(publishedChannels, channel)
	}
	// The index frame publishes only to its display channel. The confirmed-key
	// transition and symbol tick still follow, with candle persistence accepted.
	wantChannels := []string{"md:indextick:kr:001", "md:subscription:status", "md:tick:005930"}
	if shard.ticks.Load() != 1 || fact.FirstPersistAcceptedAt.IsZero() || !slices.Equal(publishedChannels, wantChannels) {
		t.Fatalf("fixture did not reach the actual shared trade/candle path: ticks=%d publications=%v want=%v accepted=%v", shard.ticks.Load(), publishedChannels, wantChannels, !fact.FirstPersistAcceptedAt.IsZero())
	}
	if tradeTicksWhileStalled != 1 {
		t.Fatalf("stalled index loss accounting blocked the shared trade/candle path: ticks=%d", tradeTicksWhileStalled)
	}
}

// LS ACK headers carry no tr_key (broker spec §12.1), so the deployed collector
// never confirmed a registration and every index frame was ineligible
// ("registration_unconfirmed"). Keyless IJ_ ACKs follow the send order of the
// generation's registrations, and a reject still consumes its slot.
func TestN16C1A_KeylessAcksConfirmRegistrationsInSendOrder(t *testing.T) {
	now := time.Date(2026, 9, 28, 9, 0, 0, 0, kstZone)
	c := n16c1aCollector(t, now) // generation 1, 001 prepared
	c.PrepareRegistration(0, 1, Sub{TrCd: indexObservationTR, TrKey: "101"})
	c.PrepareRegistration(0, 1, Sub{TrCd: indexObservationTR, TrKey: "301"})

	c.MarkSubscriptionResult(1, "", registerOK, "", now)
	c.MarkSubscriptionResult(1, "", "99999", "rejected", now)
	c.MarkSubscriptionResult(1, "", registerOK, "", now)
	failuresBefore := c.failures
	c.MarkSubscriptionResult(1, "", registerOK, "", now)

	if !c.targets["001"].registrationConfirmed || c.targets["101"].registrationConfirmed || !c.targets["301"].registrationConfirmed {
		t.Fatalf("send-order attribution failed: 001=%v 101=%v 301=%v",
			c.targets["001"].registrationConfirmed, c.targets["101"].registrationConfirmed, c.targets["301"].registrationConfirmed)
	}
	if c.targets["101"].lastError != "subscription_rejected" {
		t.Fatalf("reject must consume the 101 slot, got %q", c.targets["101"].lastError)
	}
	if c.failures != failuresBefore+1 || c.lastError != "subscription_ack_unmatched" {
		t.Fatalf("an extra keyless ACK must be reported, failures=%d lastError=%q", c.failures, c.lastError)
	}

	header, body := n16c1aFrame("001", "090000", "2600.10", "10")
	if !c.RecordFrame(1, header, body, n16c1aSession("20260928"), now.Add(time.Second)) {
		t.Fatal("frame not recorded")
	}
	records := n16c1aTicks(t, c)
	if len(records) != 1 || !records[0].RegistrationConfirmedBefore {
		t.Fatalf("frame after keyless ACK must count as registered: %#v", records)
	}
}

func TestN16C1A_KeylessAckFromAnOldGenerationIsNotAttributed(t *testing.T) {
	now := time.Date(2026, 9, 28, 9, 0, 0, 0, kstZone)
	c := n16c1aCollector(t, now)
	c.MarkSubscriptionResult(2, "", registerOK, "", now)
	if c.targets["001"].registrationConfirmed {
		t.Fatal("an ACK for another generation confirmed the current registration")
	}
}

func TestIndexObservationUsesReceiptDateWithoutCalendar(t *testing.T) {
	now := time.Date(2026, 9, 22, 0, 0, 0, 0, kstZone)
	for _, calendar := range []string{"Unknown", "KnownClosed"} {
		c := n16c1aCollector(t, now)
		c.MarkSubscriptionResult(1, "001", registerOK, "", now)
		h, b := n16c1aFrame("001", "000000", "2600.10", "10")
		if !c.RecordFrame(1, h, b, SessionState{CalendarState: calendar, MarketTradingDate: "20260921"}, now) {
			t.Fatal("received frame hidden")
		}
		r := n16c1aTicks(t, c)[0]
		if r.Jisu != "2600.10" || r.Volume != "10" || r.TradingDate == nil || *r.TradingDate != "20260922" || r.Contaminated || !r.FirstEligibleAfterJobActivation {
			t.Fatalf("calendar changed observation: %#v", r)
		}
	}
}

func TestIndexObservationMidnightUsesNearestNonFutureDate(t *testing.T) {
	now := time.Date(2026, 9, 22, 0, 0, 3, 0, kstZone)
	c := n16c1aCollector(t, now)
	c.MarkSubscriptionResult(1, "001", registerOK, "", now)
	h, b := n16c1aFrame("001", "235958", "2600.10", "10")
	if !c.RecordFrame(1, h, b, SessionState{CalendarState: "Unknown"}, now) {
		t.Fatal("received frame rejected")
	}
	r := n16c1aTicks(t, c)[0]
	want := time.Date(2026, 9, 21, 23, 59, 58, 0, kstZone).UnixMilli()
	if r.TradingDate == nil || *r.TradingDate != "20260921" || r.ProviderAtKSTMS == nil || *r.ProviderAtKSTMS != want || r.ProviderTimeDistanceMS == nil || *r.ProviderTimeDistanceMS != 5000 || r.Jisu != "2600.10" || r.Volume != "10" {
		t.Fatalf("previous-day observation mislabeled: %#v", r)
	}
}

func TestIndexObservationLatePreviousDayDoesNotResetCurrentDay(t *testing.T) {
	now := time.Date(2026, 9, 22, 0, 0, 3, 0, kstZone)
	c := n16c1aCollector(t, now)
	c.MarkSubscriptionResult(1, "001", registerOK, "", now)
	for i, frame := range []struct{ clock, volume string }{{"000001", "20"}, {"235958", "900"}, {"000005", "21"}} {
		h, b := n16c1aFrame("001", frame.clock, "2600.10", frame.volume)
		if !c.RecordFrame(1, h, b, SessionState{CalendarState: "Unknown"}, now.Add(time.Duration(i*2)*time.Second)) {
			t.Fatal("received frame rejected")
		}
	}
	r := n16c1aTicks(t, c)
	if r[1].TradingDate == nil || *r[1].TradingDate != "20260921" || !r[1].Contaminated || !strings.Contains(strings.Join(r[1].ContaminationReasons, ","), "provider_time_regressed") || r[1].FirstEligibleAfterJobActivation {
		t.Fatalf("late frame was not diagnosed: %#v", r[1])
	}
	if r[2].TradingDate == nil || *r[2].TradingDate != "20260922" || r[2].Contaminated || r[2].Volume != "21" || c.targets["001"].lastTradingDate != "20260922" {
		t.Fatalf("late frame reset current-day state: %#v", r[2])
	}
}

func TestUndatedKSTSourceTimeChoosesNearestDate(t *testing.T) {
	for _, tc := range []struct{ name, received, clock, want string }{
		{"after_midnight", "2026-09-22T00:00:03+09:00", "235958", "2026-09-21T23:59:58+09:00"},
		{"daytime_ahead", "2026-09-21T10:00:00+09:00", "100005", "2026-09-21T10:00:05+09:00"},
		{"before_midnight", "2026-09-21T23:59:59+09:00", "000001", "2026-09-22T00:00:01+09:00"},
		{"daytime_behind", "2026-09-21T10:00:00+09:00", "095955", "2026-09-21T09:59:55+09:00"},
		{"near_noon", "2026-09-21T12:00:00+09:00", "115959", "2026-09-21T11:59:59+09:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			received, _ := time.Parse(time.RFC3339, tc.received)
			want, _ := time.Parse(time.RFC3339, tc.want)
			got, err := undatedKSTSourceTime(tc.clock, received)
			if err != nil || !got.Equal(want) {
				t.Fatalf("source=%v want=%v err=%v", got, want, err)
			}
		})
	}
}

func TestIndexObservationDaytimeAheadKeepsSameDate(t *testing.T) {
	now := time.Date(2026, 9, 21, 10, 0, 0, 0, kstZone)
	c := n16c1aCollector(t, now)
	c.MarkSubscriptionResult(1, "001", registerOK, "", now)
	h, b := n16c1aFrame("001", "100005", "2600.10", "10")
	if !c.RecordFrame(1, h, b, SessionState{CalendarState: "Unknown"}, now) {
		t.Fatal("received frame rejected")
	}
	r := n16c1aTicks(t, c)[0]
	if r.TradingDate == nil || *r.TradingDate != "20260921" || r.ProviderAtKSTMS == nil || *r.ProviderAtKSTMS != now.Add(5*time.Second).UnixMilli() || r.ProviderTimeDistanceMS == nil || *r.ProviderTimeDistanceMS != -5000 || r.Contaminated || !r.FirstEligibleAfterJobActivation || r.Jisu != "2600.10" || r.Volume != "10" {
		raw, _ := json.Marshal(r)
		t.Fatalf("daytime observation date changed: %s", raw)
	}
}

func TestIndexObservationBeforeMidnightAdvancesToNearestNextDate(t *testing.T) {
	now := time.Date(2026, 9, 21, 23, 59, 59, 0, kstZone)
	c := n16c1aCollector(t, now)
	c.MarkSubscriptionResult(1, "001", registerOK, "", now)
	for i, frame := range []struct{ clock, volume string }{{"235958", "900"}, {"000001", "1"}, {"000002", "2"}} {
		h, b := n16c1aFrame("001", frame.clock, "2600.10", frame.volume)
		if !c.RecordFrame(1, h, b, SessionState{CalendarState: "Unknown"}, now.Add(time.Duration(i*2-2)*time.Second)) {
			t.Fatal("received frame rejected")
		}
	}
	r := n16c1aTicks(t, c)
	want := time.Date(2026, 9, 22, 0, 0, 1, 0, kstZone).UnixMilli()
	if r[1].TradingDate == nil || *r[1].TradingDate != "20260922" || r[1].ProviderAtKSTMS == nil || *r[1].ProviderAtKSTMS != want || r[1].ProviderTimeDistanceMS == nil || *r[1].ProviderTimeDistanceMS != -2000 || r[1].Contaminated || r[1].Volume != "1" || r[1].Jisu != "2600.10" {
		raw, _ := json.Marshal(r[1])
		t.Fatalf("next-day observation mislabeled: %s", raw)
	}
	if r[2].TradingDate == nil || *r[2].TradingDate != "20260922" || r[2].Contaminated || r[2].Volume != "2" || c.targets["001"].lastTradingDate != "20260922" || c.targets["001"].lastVolume != 2 {
		t.Fatalf("next-day state did not advance: %#v", r[2])
	}
}

func n16c1aClosedWSURL(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return "ws://" + addr
}

func TestN16C1A_InitialShardFailureMarksOwnerSocketAbsentOnce(t *testing.T) {
	now := time.Date(2026, 9, 21, 9, 0, 0, 0, kstZone)
	c := n16c1aCollector(t, now)
	f := newFeed(Config{}, nil, time.UTC)
	f.indexObservations = c
	attempts := 0
	var failuresAfterFirst, failuresAfterSecond uint64
	err := f.connectInitialShards(context.Background(), func(context.Context) error {
		attempts++
		if attempts == 2 {
			failuresAfterFirst = c.Health([]string{"001"})["observation_failures"].(uint64)
		}
		if attempts == 3 {
			failuresAfterSecond = c.Health([]string{"001"})["observation_failures"].(uint64)
		}
		if attempts < 3 {
			return &coordinatorHTTPError{UpstreamStatusError: httperr.UpstreamStatusError{Op: "/v2/ws-token", StatusCode: http.StatusUnprocessableEntity}}
		}
		return &coordinatorConfigError{message: "synthetic structural failure"}
	}, time.Millisecond, time.Millisecond)
	if err == nil {
		t.Fatal("structural failure unexpectedly succeeded")
	}
	health := c.Health([]string{"001"})
	targets := health["index_observation_targets"].([]map[string]any)
	if health["observation_status"] != "degraded" || health["observation_last_error_class"] != "owner_socket_absent" ||
		health["observation_failures"].(uint64) != 1 || failuresAfterFirst != 1 || failuresAfterSecond != 1 ||
		len(targets) != 1 || targets[0]["last_error_class"] != "owner_socket_absent" {
		t.Fatalf("owner-absent state was not recorded idempotently: health=%#v first=%d second=%d", health, failuresAfterFirst, failuresAfterSecond)
	}
	if got := feedHealthStatus(true, feedCounters{shards: 1, connected: 1}); got != "ok" {
		t.Fatalf("index owner absence changed existing feed health: %s", got)
	}
}

func TestN16C1A_RebuildFailureWithLiveOwnerDoesNotMarkAbsent(t *testing.T) {
	now := time.Date(2026, 9, 21, 9, 0, 0, 0, kstZone)
	c := n16c1aCollector(t, now)
	f := newFeed(Config{}, nil, time.UTC)
	f.indexObservations = c
	owner := NewShard(0, Config{Subscribe: []string{"trade"}, FeedMode: "krx"}, "token", nil, nil, func() string { return "본장" }, true)
	owner.indexObservations = c
	shards := []*Shard{owner}
	f.shards.Store(&shards)
	err := f.connectInitialShards(context.Background(), func(context.Context) error {
		return &coordinatorConfigError{message: "synthetic rebuild failure"}
	}, time.Millisecond, time.Millisecond)
	if err == nil {
		t.Fatal("structural failure unexpectedly succeeded")
	}
	if health := c.Health([]string{"001"}); health["observation_failures"].(uint64) != 0 || health["observation_last_error_class"] == "owner_socket_absent" {
		t.Fatalf("live owner shard was reported absent: %#v", health)
	}
}

func TestN16C1A_OwnerSocketDialFailureClearsOnGenerationAndRecounts(t *testing.T) {
	now := time.Date(2026, 9, 21, 9, 0, 0, 0, kstZone)
	c := n16c1aCollector(t, now)
	shard := NewShard(0, Config{WSURL: n16c1aClosedWSURL(t), Subscribe: []string{"trade"}, FeedMode: "krx"}, "token", nil, nil, func() string { return "본장" }, true)
	shard.indexObservations = c
	ctx := context.Background()
	if err := shard.serve(ctx); err == nil {
		t.Fatal("dial to a closed local port unexpectedly succeeded")
	}
	health := c.Health([]string{"001"})
	if health["observation_last_error_class"] != "owner_socket_absent" || health["observation_failures"].(uint64) != 1 {
		t.Fatalf("owner socket dial failure was not recorded: %#v", health)
	}
	c.BeginGeneration(0, 2)
	if health := c.Health([]string{"001"}); health["observation_last_error_class"] == "owner_socket_absent" {
		t.Fatalf("generation start did not clear owner absence: %#v", health)
	}
	if err := shard.serve(ctx); err == nil {
		t.Fatal("second dial to a closed local port unexpectedly succeeded")
	}
	if health := c.Health([]string{"001"}); health["observation_last_error_class"] != "owner_socket_absent" || health["observation_failures"].(uint64) != 2 {
		t.Fatalf("second owner-absent failure was not recounted: %#v", health)
	}
}

func TestN16C1A_OwnerAbsentNotMarkedForNonOwnerOrCanceledContext(t *testing.T) {
	now := time.Date(2026, 9, 21, 9, 0, 0, 0, kstZone)
	c := n16c1aCollector(t, now)
	nonOwner := NewShard(0, Config{WSURL: n16c1aClosedWSURL(t), Subscribe: []string{"trade"}, FeedMode: "krx"}, "token", nil, nil, func() string { return "본장" }, false)
	nonOwner.indexObservations = c
	if err := nonOwner.serve(context.Background()); err == nil {
		t.Fatal("non-owner dial to a closed local port unexpectedly succeeded")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	owner := NewShard(0, Config{WSURL: n16c1aClosedWSURL(t), Subscribe: []string{"trade"}, FeedMode: "krx"}, "token", nil, nil, func() string { return "본장" }, true)
	owner.indexObservations = c
	if err := owner.serve(canceled); err == nil {
		t.Fatal("canceled owner dial unexpectedly succeeded")
	}
	if health := c.Health([]string{"001"}); health["observation_failures"].(uint64) != 0 {
		t.Fatalf("non-owner or canceled serve marked the owner absent: %#v", health)
	}
}
