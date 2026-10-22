package handlers

// U20/H4: only 0466 gets a dedicated today-only observation recorder. Each
// snapshot retains original investor identifiers and values; there is no
// opening-time backfill, interpolation or general-purpose persistence layer.
import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type kisProgramSample struct {
	Time string           `json:"time"`
	Rows []map[string]any `json:"rows"`
}
type kisProgramDay struct {
	TR       string             `json:"tr"`
	Exchange string             `json:"exchange"`
	Market   string             `json:"market"`
	Date     string             `json:"date"`
	Samples  []kisProgramSample `json:"samples"`
}

func kisProgramPath(d *Deps, exchange, market, date string) string {
	root := "/app/data"
	if d != nil {
		root = defaultDataRootValue(d.DataRoot)
	}
	return filepath.Join(root, "shared", "market-trends", "program-investor-kis", exchange, market, date+".json")
}
func loadKISProgramSeries(d *Deps, exchange, market string, at time.Time) ([]kisProgramSample, string) {
	empty := []kisProgramSample{}
	path := kisProgramPath(d, exchange, market, kisInvestorDate(at))
	raw, err := os.ReadFile(path)
	if err != nil {
		return empty, "당일 기록이 아직 없습니다 (접속 시점 이전을 합성하지 않음)"
	}
	var day kisProgramDay
	if json.Unmarshal(raw, &day) != nil || day.TR != "HHPPG046600C1" || day.Exchange != exchange || day.Market != market || day.Date != kisInvestorDate(at) || len(day.Samples) > 800 {
		return empty, "0466 당일 기록의 축/형식을 확인할 수 없습니다"
	}
	return day.Samples, ""
}
func recordKISProgramSample(d *Deps, query map[string]string, rows []map[string]any, at time.Time) error {
	exchange, market := query["EXCH_DIV_CLS_CODE"], ""
	switch query["MRKT_DIV_CLS_CODE"] {
	case "1":
		market = "kospi"
	case "4":
		market = "kosdaq"
	default:
		return nil // 시장 코드를 모르면 코스피로 짐작해 기록하지 않는다.
	}
	if !kisProgramRecordingWindow(exchange, at) {
		return nil
	}
	// Do not turn absent/blank quantities into 0-valued curve points.
	for _, row := range rows {
		if asString(row["invr_cls_code"]) == "" || asString(row["invr_cls_name"]) == "" || asString(row["all_ntby_qty"]) == "" {
			return fmt.Errorf("0466 투자자 식별/순매수 수량 미제공 — 기록 안 함")
		}
	}
	samples, _ := loadKISProgramSeries(d, exchange, market, at)
	label := at.In(kisInvestorKST()).Format("15:04")
	sample := kisProgramSample{label, rows}
	if len(samples) > 0 && samples[len(samples)-1].Time == label {
		samples[len(samples)-1] = sample
	} else {
		samples = append(samples, sample)
	}
	path := kisProgramPath(d, exchange, market, kisInvestorDate(at))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeJSONAtomically(path, kisProgramDay{"HHPPG046600C1", exchange, market, kisInvestorDate(at), samples})
}
func kisProgramRecordingWindow(exchange string, at time.Time) bool {
	if exchange == "J" {
		return kisInvestorRecordingWindow(at)
	}
	kst := at.In(kisInvestorKST())
	minute := kst.Hour()*60 + kst.Minute()
	return kst.Weekday() != time.Saturday && kst.Weekday() != time.Sunday && minute >= 8*60 && minute < 20*60
}
func (r *KISInvestorRecorder) recordProgramOnce(at time.Time) {
	for _, exchange := range []string{"J", "NX", "UN"} {
		if !kisProgramRecordingWindow(exchange, at) {
			continue
		}
		for _, market := range []string{"kospi", "kosdaq"} {
			query, _ := kisRestQuery("program-investors", "", exchange, market, "", "", "")
			kisRestMu.Lock()
			fetchKISRestBoxLocked(r.deps, context.Background(), "program-investors", query, at)
			kisRestMu.Unlock()
		}
	}
}
