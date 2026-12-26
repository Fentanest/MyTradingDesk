// N14-B0 is a measurement-only reader harness for the proposed last-known
// quote store.
//
// Conclusion: restore cost and simultaneous checkpoint/journal/tmp disk use
// must be measured from the same full-catalog candidate used by the feed-side
// writer harness. Restore runs in fresh child processes so MaxRSS is not
// polluted by fixture generation in the parent test process.
//
// Rejected: restoring through Redis or feeding restored snapshots back through
// the live tick path. Both would measure a different contract and could mutate
// product state; this harness uses only files below testing.TempDir and local
// child processes.
package marketdata

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	n14B0RestoreEnv          = "N14_B0_RESTORE_CHECKPOINT"
	n14B0RestoreResultPrefix = "N14B0_RESTORE_RESULT "
	n14B0RestoreSeed         = testkit.MeasurementSeed
	n14B0RestoreKRCount      = testkit.MeasurementKRCount
	n14B0RestoreUSCount      = testkit.MeasurementUSCount
	n14B0RestoreExpectedKeys = testkit.MeasurementExpectedTotalKeys
	n14B0RestoreRepetitions  = 5
)

type n14B0RestoreRecord = testkit.MeasurementRecord

type n14B0RestoreChildResult struct {
	Records      int    `json:"records"`
	ElapsedUS    int64  `json:"elapsed_us"`
	DigestSHA256 string `json:"digest_sha256"`
}

func TestMain(m *testing.M) {
	if checkpoint := strings.TrimSpace(os.Getenv(n14B0RestoreEnv)); checkpoint != "" {
		if err := n14B0RunRestoreChild(checkpoint); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "n14-b0 restore child: %v\n", err)
			os.Exit(2)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func n14B0WriteCheckpoint(path string) (int64, string, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, "", err
	}
	buffered := bufio.NewWriterSize(file, 1<<20)
	digest := sha256.New()
	count := 0
	writeErr := testkit.ForEachMeasurementRecord(func(_ n14B0RestoreRecord, raw []byte) error {
		if _, err := buffered.Write(raw); err != nil {
			return err
		}
		if err := buffered.WriteByte('\n'); err != nil {
			return err
		}
		_, _ = digest.Write(raw)
		_, _ = digest.Write([]byte{'\n'})
		count++
		return nil
	})
	if writeErr == nil {
		writeErr = buffered.Flush()
	}
	if writeErr == nil {
		writeErr = file.Sync()
	}
	closeErr := file.Close()
	if writeErr != nil {
		return 0, "", writeErr
	}
	if closeErr != nil {
		return 0, "", closeErr
	}
	if count != n14B0RestoreExpectedKeys {
		return 0, "", fmt.Errorf("checkpoint records = %d, want %d", count, n14B0RestoreExpectedKeys)
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0, "", err
	}
	return info.Size(), hex.EncodeToString(digest.Sum(nil)), nil
}

func n14B0CopyAndSync(source, destination string) (int64, error) {
	in, err := os.Open(source)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	written, copyErr := io.Copy(out, in)
	if copyErr == nil {
		copyErr = out.Sync()
	}
	closeErr := out.Close()
	if copyErr != nil {
		return 0, copyErr
	}
	if closeErr != nil {
		return 0, closeErr
	}
	return written, nil
}

func n14B0AllocatedBytes(path string) (int64, error) {
	var stat syscall.Stat_t
	if err := syscall.Stat(path, &stat); err != nil {
		return 0, err
	}
	return stat.Blocks * 512, nil
}

func n14B0RunRestoreChild(checkpoint string) error {
	startedAt := time.Now()
	file, err := os.Open(checkpoint)
	if err != nil {
		return err
	}
	defer file.Close()

	restored := make(map[string]n14B0RestoreRecord, n14B0RestoreExpectedKeys)
	digest := sha256.New()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 2<<20)
	for scanner.Scan() {
		raw := scanner.Bytes()
		var record n14B0RestoreRecord
		if err := json.Unmarshal(raw, &record); err != nil {
			return err
		}
		key := testkit.MeasurementKey(record)
		if key == "" {
			return fmt.Errorf("empty restore key")
		}
		if _, exists := restored[key]; exists {
			return fmt.Errorf("duplicate restore key %q", key)
		}
		restored[key] = record
		_, _ = digest.Write(raw)
		_, _ = digest.Write([]byte{'\n'})
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if len(restored) != n14B0RestoreExpectedKeys {
		return fmt.Errorf("restored records = %d, want %d", len(restored), n14B0RestoreExpectedKeys)
	}
	result := n14B0RestoreChildResult{
		Records:      len(restored),
		ElapsedUS:    time.Since(startedAt).Microseconds(),
		DigestSHA256: hex.EncodeToString(digest.Sum(nil)),
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	_, err = fmt.Printf("%s%s\n", n14B0RestoreResultPrefix, raw)
	return err
}

func n14B0ParseRestoreOutput(output []byte) (n14B0RestoreChildResult, error) {
	for _, line := range bytes.Split(output, []byte{'\n'}) {
		if !bytes.HasPrefix(line, []byte(n14B0RestoreResultPrefix)) {
			continue
		}
		var result n14B0RestoreChildResult
		if err := json.Unmarshal(bytes.TrimPrefix(line, []byte(n14B0RestoreResultPrefix)), &result); err != nil {
			return n14B0RestoreChildResult{}, err
		}
		return result, nil
	}
	return n14B0RestoreChildResult{}, fmt.Errorf("restore result missing from %q", output)
}

func TestN14B0ConcurrentDiskAndRestore(t *testing.T) {
	root := t.TempDir()
	checkpoint := filepath.Join(root, "checkpoint.jsonl")
	journal := filepath.Join(root, "journal.jsonl")
	temporary := filepath.Join(root, "checkpoint.tmp")

	checkpointBytes, fixtureDigest, err := n14B0WriteCheckpoint(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	journalBytes, err := n14B0CopyAndSync(checkpoint, journal)
	if err != nil {
		t.Fatal(err)
	}
	temporaryBytes, err := n14B0CopyAndSync(checkpoint, temporary)
	if err != nil {
		t.Fatal(err)
	}
	checkpointAllocated, err := n14B0AllocatedBytes(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	journalAllocated, err := n14B0AllocatedBytes(journal)
	if err != nil {
		t.Fatal(err)
	}
	temporaryAllocated, err := n14B0AllocatedBytes(temporary)
	if err != nil {
		t.Fatal(err)
	}

	restoreTimes := make([]int64, 0, n14B0RestoreRepetitions)
	maxRSSBytes := make([]int64, 0, n14B0RestoreRepetitions)
	for i := 0; i < n14B0RestoreRepetitions; i++ {
		cmd := exec.Command(os.Args[0], "-test.run=^$")
		cmd.Env = append(os.Environ(), n14B0RestoreEnv+"="+checkpoint, "GOMAXPROCS=1")
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("restore repetition %d: %v\n%s", i+1, err, output)
		}
		result, err := n14B0ParseRestoreOutput(output)
		if err != nil {
			t.Fatal(err)
		}
		if result.Records != n14B0RestoreExpectedKeys || result.DigestSHA256 != fixtureDigest {
			t.Fatalf("restore repetition %d mismatch: %+v digest want %s", i+1, result, fixtureDigest)
		}
		usage, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage)
		if !ok {
			t.Fatalf("restore repetition %d: Rusage unavailable", i+1)
		}
		restoreTimes = append(restoreTimes, result.ElapsedUS)
		// Linux ru_maxrss is KiB. The completion report records this host/OS
		// condition so the unit conversion is not silently reused elsewhere.
		maxRSSBytes = append(maxRSSBytes, usage.Maxrss*1024)
	}

	metric := map[string]any{
		"schema":      "n14-b0-measurement-v1",
		"measurement": "concurrent_disk_restore",
		"fixture": map[string]any{
			"seed":                    n14B0RestoreSeed,
			"expanded_records_sha256": fixtureDigest,
			"records":                 n14B0RestoreExpectedKeys,
			"candidate_format":        "uncompressed-jsonl",
			"external_or_redis_calls": 0,
		},
		"simultaneous_disk_bytes": map[string]any{
			"logical": map[string]any{
				"checkpoint": checkpointBytes,
				"journal":    journalBytes,
				"tmp":        temporaryBytes,
				"total":      checkpointBytes + journalBytes + temporaryBytes,
			},
			"allocated": map[string]any{
				"checkpoint": checkpointAllocated,
				"journal":    journalAllocated,
				"tmp":        temporaryAllocated,
				"total":      checkpointAllocated + journalAllocated + temporaryAllocated,
				"unit_basis": "st_blocks*512",
			},
		},
		"restore": map[string]any{
			"repetitions":               n14B0RestoreRepetitions,
			"elapsed_us_samples":        restoreTimes,
			"elapsed_us":                testkit.MeasurementStats64(restoreTimes),
			"process_max_rss_b_samples": maxRSSBytes,
			"process_max_rss_b":         testkit.MeasurementStats64(maxRSSBytes),
		},
	}
	raw, err := json.Marshal(metric)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("N14B0_METRIC %s", raw)
}
