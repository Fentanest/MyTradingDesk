package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const f2KISNoticeFixtureSHA256 = "4cca3af06e2162c363649fdb3750904057382de0141f4cfb0318fa1f6af5e8fc"

func f2KISNoticeFixture(t *testing.T) []byte {
	t.Helper()
	cases := []struct {
		trID   string
		values []string
	}{
		{"H0STCNI0", []string{
			"SYNTHETIC_CUST", "SYNTHETIC_ACCOUNT_SENTINEL", "1001", "0999", "02", "00", "00", "00",
			"005930", "3", "71000", "101530", "N", "2", "Y", "001", "10", "SYNTHETIC_NAME",
			"71000", "KRX", "N", "", "", "", "SYNTHETIC_STOCK", "71000",
		}},
		{"H0GSCNI0", []string{
			"SYNTHETIC_CUST", "SYNTHETIC_ACCOUNT_SENTINEL", "1001", "0999", "02", "00", "2", "AAPL",
			"3", "211.25", "101530", "N", "2", "Y", "001", "10", "SYNTHETIC_NAME", "SYNTHETIC_STOCK",
			"NASD", "10", "", "040000", "200000", "0", "211.250000000000",
		}},
	}
	rows := make([]fillNotice, 0, len(cases))
	for index, tc := range cases {
		frames, err := decodeKISNotice(tc.trID, "001", strings.Join(tc.values, "^"))
		if err != nil || len(frames) != 1 {
			t.Fatalf("decodeKISNotice(%s): frames=%d err=%v", tc.trID, len(frames), err)
		}
		if frames[0].body["ACNT_NO"] != "SYNTHETIC_ACCOUNT_SENTINEL" || frames[0].body["CNTG_YN"] != "2" {
			t.Fatalf("%s fixture did not retain broker columns", tc.trID)
		}
		rows = append(rows, fillNotice{Provider: providerKIS, TrCd: tc.trID,
			RecvTS: 1777000000000 + int64(index), Seq: uint64(index + 1),
			SessionID: "SYNTHETIC_SESSION_SENTINEL", Body: frames[0].body})
	}
	raw, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(raw, '\n')
}

func TestF2KISNoticeProducerConsumerFixture(t *testing.T) {
	path := filepath.Join("..", "..", "..", "tests", "fixtures", "f2_kis_notice_decoder.json")
	generated := f2KISNoticeFixture(t)
	if os.Getenv("F2_WRITE_KIS_NOTICE_FIXTURE") == "1" {
		if err := os.WriteFile(path, generated, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	actual, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	gotSHA := fmt.Sprintf("%x", sha256.Sum256(generated))
	if gotSHA != f2KISNoticeFixtureSHA256 || !bytes.Equal(actual, generated) {
		t.Fatalf("KIS producer fixture drift: generated SHA=%s pinned SHA=%s file_equal=%v", gotSHA, f2KISNoticeFixtureSHA256, bytes.Equal(actual, generated))
	}
}
