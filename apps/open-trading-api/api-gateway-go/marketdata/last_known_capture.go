package marketdata

import (
	"crypto/sha256"
	"os"
	"path/filepath"
)

// A captured complete prefix is a valid generation while the writer appends.
// Checkpoint replacement, journal truncation and captured-prefix edits are not.
func (r *LastKnownReader) capturedGenerationValid(fp lastKnownFingerprint, files [2]os.FileInfo, sums [2][sha256.Size]byte) (bool, error) {
	after, again, _, err := r.statLocked()
	if err != nil {
		return false, err
	}
	if !sameLastKnownFiles(files, again) {
		return false, nil
	}
	if after == fp {
		return true, nil
	}
	if after.checkpointSize != fp.checkpointSize || after.checkpointTime != fp.checkpointTime || after.journalSize < fp.journalSize {
		return false, nil
	}
	// Revalidate the captured prefix, not an unbounded moving EOF. New appended
	// records belong to the next read, while edits/rotation invalidate this one.
	if files[1] != nil {
		if _, _, err := readLastKnownReaderSnapshot(filepath.Join(r.root, "journal.jsonl"), files[1], files[1].Size(), sums[1], func(LastKnownRecord) error { return nil }); err != nil {
			return false, nil
		}
	}
	final, last, _, err := r.statLocked()
	if err != nil {
		return false, err
	}
	return sameLastKnownFiles(files, last) && final.checkpointSize == fp.checkpointSize && final.checkpointTime == fp.checkpointTime && final.journalSize >= fp.journalSize, nil
}
