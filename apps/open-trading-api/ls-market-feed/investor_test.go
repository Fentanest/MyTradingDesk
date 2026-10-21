package main

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 픽스처는 LS 스펙(docs/broker-apis/ls-sec-openapi-tr-field-spec.json)의 BMT/UBT
// resExample body 를 그대로 옮긴 것이다(주말/장 마감에는 실프레임이 오지 않는다).
// 슬롯 순서만 사람이 읽기 좋게 재배열했고 값은 한 자도 바꾸지 않았다.

const investorFixtureBMT = `{
  "tjjtime": "09510001",
  "upcode": "001",
  "tjjcode0": "0000",
  "msvolume0": "1134",
  "mdvolume0": "318",
  "msvol0": "817",
  "msvalue0": "464",
  "mdvalue0": "177",
  "msval0": "287",
  "tjjcode1": "0008",
  "msvolume1": "162016",
  "mdvolume1": "155078",
  "msvol1": "6938",
  "msvalue1": "26664",
  "mdvalue1": "26157",
  "msval1": "507",
  "tjjcode2": "0017",
  "msvolume2": "26797",
  "mdvolume2": "30775",
  "msvol2": "-3978",
  "msvalue2": "7893",
  "mdvalue2": "7432",
  "msval2": "461",
  "tjjcode3": "0018",
  "msvolume3": "8054",
  "mdvolume3": "9338",
  "msvol3": "-1284",
  "msvalue3": "5208",
  "mdvalue3": "5963",
  "msval3": "-755",
  "tjjcode4": "0001",
  "msvolume4": "1751",
  "mdvolume4": "4204",
  "msvol4": "-2453",
  "msvalue4": "710",
  "mdvalue4": "2218",
  "msval4": "-1508",
  "tjjcode5": "0003",
  "msvolume5": "562",
  "mdvolume5": "333",
  "msvol5": "229",
  "msvalue5": "274",
  "mdvalue5": "110",
  "msval5": "165",
  "tjjcode6": "0004",
  "msvolume6": "7",
  "mdvolume6": "47",
  "msvol6": "-39",
  "msvalue6": "6",
  "mdvalue6": "4",
  "msval6": "1",
  "tjjcode7": "0002",
  "msvolume7": "277",
  "mdvolume7": "59",
  "msvol7": "219",
  "msvalue7": "84",
  "mdvalue7": "24",
  "msval7": "60",
  "tjjcode8": "0005",
  "msvolume8": "28",
  "mdvolume8": "6",
  "msvol8": "22",
  "msvalue8": "12",
  "mdvalue8": "1",
  "msval8": "11",
  "tjjcode9": "0006",
  "msvolume9": "4294",
  "mdvolume9": "4372",
  "msvol9": "-78",
  "msvalue9": "3658",
  "mdvalue9": "3430",
  "msval9": "228",
  "tjjcode10": "0011",
  "msvolume10": "0",
  "mdvolume10": "0",
  "msvol10": "0",
  "msvalue10": "0",
  "mdvalue10": "0",
  "msval10": "0",
  "tjjcode11": "0007",
  "msvolume11": "1263",
  "mdvolume11": "2939",
  "msvol11": "-1676",
  "msvalue11": "228",
  "mdvalue11": "440",
  "msval11": "-212"
}`

const investorFixtureUBT = `{
  "tjjtime": "16460001",
  "upcode": "001",
  "ex_upcode": "U001",
  "tjjcode0": "0000",
  "msvolume0": "1410",
  "mdvolume0": "2589",
  "msvol0": "-1178",
  "msvalue0": "907",
  "mdvalue0": "1344",
  "msval0": "-437",
  "tjjcode1": "0008",
  "msvolume1": "342538",
  "mdvolume1": "338330",
  "msvol1": "4208",
  "msvalue1": "54772",
  "mdvalue1": "55426",
  "msval1": "-655",
  "tjjcode2": "0017",
  "msvolume2": "85505",
  "mdvolume2": "89719",
  "msvol2": "-4214",
  "msvalue2": "24751",
  "mdvalue2": "25515",
  "msval2": "-764",
  "tjjcode3": "0018",
  "msvolume3": "29246",
  "mdvolume3": "30145",
  "msvol3": "-899",
  "msvalue3": "17448",
  "mdvalue3": "16752",
  "msval3": "697",
  "tjjcode4": "0001",
  "msvolume4": "10244",
  "mdvolume4": "7630",
  "msvol4": "2614",
  "msvalue4": "4945",
  "mdvalue4": "3649",
  "msval4": "1296",
  "tjjcode5": "0003",
  "msvolume5": "2663",
  "mdvolume5": "3000",
  "msvol5": "-337",
  "msvalue5": "1490",
  "mdvalue5": "1568",
  "msval5": "-78",
  "tjjcode6": "0004",
  "msvolume6": "82",
  "mdvolume6": "164",
  "msvol6": "-82",
  "msvalue6": "55",
  "mdvalue6": "78",
  "msval6": "-23",
  "tjjcode7": "0002",
  "msvolume7": "809",
  "mdvolume7": "1125",
  "msvol7": "-316",
  "msvalue7": "499",
  "mdvalue7": "566",
  "msval7": "-66",
  "tjjcode8": "0005",
  "msvolume8": "474",
  "mdvolume8": "738",
  "msvol8": "-264",
  "msvalue8": "287",
  "mdvalue8": "87",
  "msval8": "200",
  "tjjcode9": "0006",
  "msvolume9": "13560",
  "mdvolume9": "14896",
  "msvol9": "-1335",
  "msvalue9": "9262",
  "mdvalue9": "9457",
  "msval9": "-196",
  "tjjcode10": "0011",
  "msvolume10": "0",
  "mdvolume10": "0",
  "msvol10": "0",
  "msvalue10": "0",
  "mdvalue10": "0",
  "msval10": "0",
  "tjjcode11": "0007",
  "msvolume11": "4179",
  "mdvolume11": "3275",
  "msvol11": "905",
  "msvalue11": "1492",
  "mdvalue11": "770",
  "msval11": "722"
}`

// investorBody decodes a fixture with the same decoder settings receive() uses
// (UseNumber) so the parser sees production-shaped values.
func investorBody(t *testing.T, raw string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var body map[string]any
	if err := dec.Decode(&body); err != nil {
		t.Fatalf("fixture decode: %v", err)
	}
	return body
}

func wantField(t *testing.T, snap map[string]string, key, want string) {
	t.Helper()
	if got := snap[key]; got != want {
		t.Errorf("%s=%q want %q", key, got, want)
	}
}

func snapInt(t *testing.T, snap map[string]string, key string) int64 {
	t.Helper()
	v, ok := snap[key]
	if !ok {
		t.Fatalf("field %s missing: %+v", key, snap)
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		t.Fatalf("field %s=%q not an integer: %v", key, v, err)
	}
	return n
}

// BMT(KRX 코스피) 프레임 정규화. ex_upcode 는 BMT 프레임에 없으므로 exchange+upcode
// 로 합성되어야 한다.
func TestNormalizeInvestorBMT(t *testing.T) {
	target := investorCatalog["krx:kospi"]
	snap := normalizeInvestor(target, investorBody(t, investorFixtureBMT), "정규장", 1, 1)

	wantField(t, snap, "kind", "investor")
	wantField(t, snap, "target", "krx:kospi")
	wantField(t, snap, "venue", "krx")
	wantField(t, snap, "exchange", "K")
	wantField(t, snap, "market", "kospi")
	wantField(t, snap, "tr_cd", "BMT")
	wantField(t, snap, "upcode", "001")
	wantField(t, snap, "ex_upcode", "K001") // 프레임에 없어 합성
	wantField(t, snap, "time", "09510001")
	wantField(t, snap, "label", "09:51")
	wantField(t, snap, "session", "정규장")
	wantField(t, snap, "value_unit", "백만원")
	wantField(t, snap, "volume_unit", "천주")
	wantField(t, snap, "value_scale", "1")
	wantField(t, snap, "volume_scale", "1")
	wantField(t, snap, "slot_codes", "0000,0008,0017,0018,0001,0003,0004,0002,0005,0006,0011,0007")

	// 순매수는 msval/msvol 원문 × 배율(재계산 금지).
	wantField(t, snap, "net_value_individual", "507")         // 원문 백만원 유지
	wantField(t, snap, "net_volume_individual", "6938")       // msvol1 6938 × 1
	wantField(t, snap, "net_value_foreign_total", "461")      // msval2 461
	wantField(t, snap, "net_value_institution_total", "-755") // msval3 -755
	wantField(t, snap, "net_value_securities", "-1508")       // msval4 -1508
	wantField(t, snap, "net_value_private_fund", "287")       // msval0 287
	wantField(t, snap, "net_value_other_corp", "-212")        // msval11 -212
	wantField(t, snap, "net_value_state_org", "0")            // msval10 0

	// 총계는 시장 총계 주체 5종(개인/외인계/기관계/기타법인/국가)만 합산한다.
	wantField(t, snap, "total_buy_value", "39993")
	wantField(t, snap, "total_sell_value", "39992")
	wantField(t, snap, "total_buy_volume", "198130")  // 천주
	wantField(t, snap, "total_sell_volume", "198130") // 천주

	// 제로섬 자가진단: 원문 1틱(=1 백만원) 이내여야 한다.
	if got := snapInt(t, snap, "net_check_value"); got < -1 || got > 1 {
		t.Errorf("net_check_value=%d, 제로섬(±1틱)에서 벗어남", got)
	}

	// 프레임에 등장하지 않은 주체는 **필드 자체가 없어야** 한다("정보 없음" != 0).
	for _, absent := range []string{"net_value_foreign_registered", "net_value_foreign_unregistered", "net_value_other_total"} {
		if _, ok := snap[absent]; ok {
			t.Errorf("%s should be absent (코드 미등장): %q", absent, snap[absent])
		}
	}
}

// UBT(통합 코스피) 프레임 정규화. ex_upcode 는 프레임 값(U001)을 그대로 쓴다.
func TestNormalizeInvestorUBT(t *testing.T) {
	target := investorCatalog["unified:kospi"]
	snap := normalizeInvestor(target, investorBody(t, investorFixtureUBT), "통합", 1, 1)

	wantField(t, snap, "target", "unified:kospi")
	wantField(t, snap, "venue", "unified")
	wantField(t, snap, "exchange", "U")
	wantField(t, snap, "market", "kospi")
	wantField(t, snap, "tr_cd", "UBT")
	wantField(t, snap, "upcode", "001")
	wantField(t, snap, "ex_upcode", "U001") // 프레임 값 우선
	wantField(t, snap, "label", "16:46")
	wantField(t, snap, "session", "통합")

	wantField(t, snap, "net_value_individual", "-655")       // msval1 -655
	wantField(t, snap, "net_value_foreign_total", "-764")    // msval2 -764
	wantField(t, snap, "net_value_institution_total", "697") // msval3 697
	wantField(t, snap, "net_volume_foreign_total", "-4214")

	wantField(t, snap, "total_buy_value", "98463")
	wantField(t, snap, "total_sell_value", "98463")
	wantField(t, snap, "total_buy_volume", "461468")
	wantField(t, snap, "total_sell_volume", "461469")
	wantField(t, snap, "net_check_value", "0")
}

// 기관계 분해 항등식(0018 = 0000+0001+0002+0003+0004+0005+0006, 국가 0011 미포함)이
// 두 픽스처 모두에서 독립 반올림 오차 1틱 안에 성립하는지 — 슬롯 매핑이 어긋나면
// 여기서 크게 깨진다.
func TestInvestorInstitutionDecomposition(t *testing.T) {
	cases := []struct {
		name    string
		target  InvestorTarget
		fixture string
	}{
		{"BMT", investorCatalog["krx:kospi"], investorFixtureBMT},
		{"UBT", investorCatalog["unified:kospi"], investorFixtureUBT},
	}
	parts := []string{"private_fund", "securities", "insurance", "invest_trust", "bank", "merchant_bank", "pension_fund"}
	for _, c := range cases {
		snap := normalizeInvestor(c.target, investorBody(t, c.fixture), "정규장", 1, 1)
		for _, axis := range []string{"net_value_", "net_volume_"} {
			var sum int64
			for _, p := range parts {
				sum += snapInt(t, snap, axis+p)
			}
			total := snapInt(t, snap, axis+"institution_total")
			if d := sum - total; d < -1 || d > 1 {
				t.Errorf("%s %s 기관 세부합 %d vs 기관계 %d (Δ=%d)", c.name, axis, sum, total, d)
			}
		}
	}
}

// props 의 슬롯 라벨은 오기가 있다(BMT props 는 tjjcode10 을 "선물업자"라 적었지만
// 값은 0011 = 국가다). 매핑은 반드시 슬롯 인덱스가 아니라 tjjcodeN 의 **값**으로
// 이뤄져야 한다.
func TestInvestorMappingUsesCodeNotSlotIndex(t *testing.T) {
	if investorFieldForCode("0011") != "state_org" {
		t.Fatalf("0011 must map to state_org (t1602/t1621 국가), got %q", investorFieldForCode("0011"))
	}
	if investorFieldForCode("0017") != "foreign_total" {
		t.Fatalf("0017 must map to foreign_total (t1702 의 tjj0017 배치와 혼동 금지), got %q", investorFieldForCode("0017"))
	}

	// 슬롯 순서를 뒤집어도 같은 코드는 같은 필드로 간다.
	body := investorBody(t, investorFixtureBMT)
	body["tjjcode1"], body["tjjcode11"] = body["tjjcode11"], body["tjjcode1"]
	body["msval1"], body["msval11"] = body["msval11"], body["msval1"]
	snap := normalizeInvestor(investorCatalog["krx:kospi"], body, "정규장", 100, 1)
	wantField(t, snap, "net_value_individual", "50700")
	wantField(t, snap, "net_value_other_corp", "-21200")
}

// 미상 투자자코드는 드롭한다(다른 주체 값으로 흘러들면 안 된다). 등장 사실 자체는
// slot_codes 에 남아 관측 가능해야 한다.
func TestNormalizeInvestorDropsUnknownCode(t *testing.T) {
	body := investorBody(t, investorFixtureBMT)
	body["tjjcode0"] = "9999"
	snap := normalizeInvestor(investorCatalog["krx:kospi"], body, "정규장", 100, 1)
	if _, ok := snap["net_value_private_fund"]; ok {
		t.Errorf("미상 코드 슬롯이 살아남음: %q", snap["net_value_private_fund"])
	}
	if !strings.HasPrefix(snap["slot_codes"], "9999,") {
		t.Errorf("slot_codes 에 미상 코드가 남아야 한다: %q", snap["slot_codes"])
	}
	unknown := unknownInvestorCodes(body)
	if len(unknown) != 1 || unknown[0] != "9999" {
		t.Errorf("unknownInvestorCodes=%v want [9999]", unknown)
	}
	if got := unknownInvestorCodes(investorBody(t, investorFixtureUBT)); len(got) != 0 {
		t.Errorf("정상 프레임에 미상 코드 보고: %v", got)
	}
}

// NBT/UBT props 는 값 타입을 숫자로 선언한다(BMT 는 문자). 파서는 양쪽을 다 받아야 한다.
func TestNormalizeInvestorAcceptsNumericFrame(t *testing.T) {
	numeric := `{"tjjtime":16460001,"upcode":1,"ex_upcode":"U001",
	  "tjjcode0":"0008","msvolume0":342538,"mdvolume0":338330,"msvol0":4208,
	  "msvalue0":54772,"mdvalue0":55426,"msval0":-655}`
	snap := normalizeInvestor(investorCatalog["unified:kospi"], investorBody(t, numeric), "통합", 1, 1)
	wantField(t, snap, "net_value_individual", "-655")
	wantField(t, snap, "net_volume_individual", "4208")
	wantField(t, snap, "total_buy_value", "54772")
	wantField(t, snap, "label", "16:46")
	// upcode 가 숫자 1 로 와도 원문 그대로 싣는다(합성 ex_upcode 는 프레임 값이 있으므로 미사용).
	wantField(t, snap, "upcode", "1")
}

// 배율 필드는 제거하지 않는다. 명시적 override는 값과 metadata에 함께 적용돼야 한다.
func TestNormalizeInvestorScaleOverride(t *testing.T) {
	snap := normalizeInvestor(investorCatalog["krx:kospi"], investorBody(t, investorFixtureBMT), "정규장", 100, 1)
	wantField(t, snap, "net_value_individual", "50700")
	wantField(t, snap, "value_scale", "100")
	wantField(t, snap, "total_buy_value", "3999300")
}

type investorValueScaleFixture struct {
	TimestampToleranceSeconds int64 `json:"timestamp_tolerance_seconds"`
	ValueToleranceMillionKRW  int64 `json:"value_tolerance_million_krw"`
	ExpectedValueScale        int64 `json:"expected_value_scale"`
	UBT                       struct {
		RawFrame               map[string]any `json:"raw_frame"`
		RedisSnapshotBeforeFix struct {
			Time       string           `json:"time"`
			ValueScale int64            `json:"value_scale"`
			NetValue   map[string]int64 `json:"net_value"`
		} `json:"redis_snapshot_before_fix"`
		T1602Row struct {
			Time      string           `json:"time"`
			Investors map[string]int64 `json:"investors"`
		} `json:"t1602_row"`
	} `json:"ubt"`
	NonPropagation []struct {
		TrCd         string           `json:"tr_cd"`
		RawTime      string           `json:"raw_time"`
		T1602Time    string           `json:"t1602_time"`
		RawNetValues map[string]int64 `json:"raw_net_values"`
		T1602Values  map[string]int64 `json:"t1602_values"`
	} `json:"non_propagation"`
}

func TestInvestorValueScaleThreeLegFixture(t *testing.T) {
	raw, err := os.ReadFile("testdata/investor_value_scale_3leg_20260902.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture investorValueScaleFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.ExpectedValueScale != 1 {
		t.Fatalf("canonical value scale = %d, want 1", fixture.ExpectedValueScale)
	}
	rawTime, ok := fixture.UBT.RawFrame["tjjtime"].(string)
	if !ok {
		t.Fatalf("UBT raw tjjtime=%T, want string", fixture.UBT.RawFrame["tjjtime"])
	}
	if delta := investorFixtureClockDelta(
		rawTime,
		fixture.UBT.T1602Row.Time,
	); delta > fixture.TimestampToleranceSeconds {
		t.Fatalf("UBT/t1602 timestamp delta=%ds, tolerance=%ds", delta, fixture.TimestampToleranceSeconds)
	}

	normalized := normalizeInvestor(
		investorCatalog["unified:kospi"],
		fixture.UBT.RawFrame,
		"동시호가",
		fixture.ExpectedValueScale,
		1,
	)
	for field, t1602Value := range fixture.UBT.T1602Row.Investors {
		got := snapInt(t, normalized, "net_value_"+field)
		if delta := absInt64(got - t1602Value); delta > fixture.ValueToleranceMillionKRW {
			t.Errorf("UBT %s normalized=%d t1602=%d delta=%d", field, got, t1602Value, delta)
		}
		legacy := fixture.UBT.RedisSnapshotBeforeFix.NetValue[field]
		if legacy != got*fixture.UBT.RedisSnapshotBeforeFix.ValueScale {
			t.Errorf("legacy Redis %s=%d, raw %d × scale %d", field, legacy, got, fixture.UBT.RedisSnapshotBeforeFix.ValueScale)
		}
	}

	// The same default applies to BMT/NBT. Their independently observed raw and
	// t1602 vectors must remain equal, proving that the UBT repair has no 100x
	// propagation into either neighboring axis.
	if len(fixture.NonPropagation) != 2 {
		t.Fatalf("non-propagation fixture count=%d, want BMT+NBT", len(fixture.NonPropagation))
	}
	for _, axis := range fixture.NonPropagation {
		if delta := investorFixtureClockDelta(axis.RawTime, axis.T1602Time); delta > fixture.TimestampToleranceSeconds {
			t.Errorf("%s timestamp delta=%ds", axis.TrCd, delta)
		}
		for field, rawValue := range axis.RawNetValues {
			if delta := absInt64(rawValue*fixture.ExpectedValueScale - axis.T1602Values[field]); delta > fixture.ValueToleranceMillionKRW {
				t.Errorf("%s %s raw=%d t1602=%d delta=%d", axis.TrCd, field, rawValue, axis.T1602Values[field], delta)
			}
		}
	}
}

func TestInvestorValueScaleDefaultIsCanonicalOne(t *testing.T) {
	t.Setenv("LS_FEED_INVESTOR_VALUE_SCALE", "")
	if got := LoadConfig().InvestorValueScale; got != 1 {
		t.Fatalf("default investor value scale=%d, want 1", got)
	}
}

func investorFixtureClockDelta(left, right string) int64 {
	parse := func(raw string) int64 {
		raw = strings.TrimSpace(raw)
		if len(raw) < 6 {
			return 1 << 30
		}
		hour, _ := strconv.ParseInt(raw[:2], 10, 64)
		minute, _ := strconv.ParseInt(raw[2:4], 10, 64)
		second, _ := strconv.ParseInt(raw[4:6], 10, 64)
		return hour*3600 + minute*60 + second
	}
	return absInt64(parse(left) - parse(right))
}

func absInt64(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}

func TestInvestorLabel(t *testing.T) {
	cases := map[string]string{"09510001": "09:51", "16460001": "16:46", "090": "", "": ""}
	for in, want := range cases {
		if got := investorLabel(in); got != want {
			t.Errorf("investorLabel(%q)=%q want %q", in, got, want)
		}
	}
}

// 빈/비정상 tjjtime 프레임은 시계열 x축을 만들 수 없다. label 을 비워서 PublishInvestor
// 가 append 를 건너뛰게 하고(그렇지 않으면 "분당 1건" 규약이 깨지고 중복 억제가 무력화돼
// 보존 한도 밖으로 정상 데이터가 밀려난다), 스냅샷 값(당일 누적)은 그대로 살린다.
func TestNormalizeInvestorInvalidTimeSkipsSeries(t *testing.T) {
	// "abcd1234"/"2500"/"1260" 은 길이만 보면 통과해 "ab:cd"/"25:00"/"12:60" 이 되던 값들이다.
	for _, tjj := range []string{"", "   ", "090", "abcd1234", "99999999", "2500", "1260", "12:40"} {
		body := investorBody(t, investorFixtureBMT)
		body["tjjtime"] = tjj
		snap := normalizeInvestor(investorCatalog["krx:kospi"], body, "정규장", 100, 1)
		if snap["label"] != "" {
			t.Errorf("tjjtime=%q label=%q, want 빈 라벨", tjj, snap["label"])
		}
		if investorLabelValid(snap["label"]) {
			t.Errorf("tjjtime=%q 가 시계열 append 판정을 통과했다", tjj)
		}
		// 시각축만 못 쓸 뿐 누적 값과 원문 시각은 스냅샷에 그대로 남아야 한다.
		wantField(t, snap, "net_value_individual", "50700")
		wantField(t, snap, "time", strings.TrimSpace(tjj))
		wantField(t, snap, "date", investorTradeDate(time.Now()))
	}
	// 가드가 정상 프레임을 과잉 차단하지 않는지(BMT/UBT 양쪽) 확인한다.
	for _, fx := range []struct{ id, raw string }{
		{"krx:kospi", investorFixtureBMT},
		{"unified:kospi", investorFixtureUBT},
	} {
		snap := normalizeInvestor(investorCatalog[fx.id], investorBody(t, fx.raw), "정규장", 100, 1)
		if !investorLabelValid(snap["label"]) {
			t.Errorf("%s 정상 프레임 label=%q 가 무효 판정", fx.id, snap["label"])
		}
	}
}

// 카탈로그에 없는 target id 는 등록하지 않는다 — 추측한 tr_key 를 소켓에 올리지 않기
// 위한 1차 방어선(계약서 §1.1/§1.2).
func TestSelectInvestorTargets(t *testing.T) {
	got := SelectInvestorTargets([]string{"krx:kospi", "krx:kospi200", "없는키", "krx:kosdaq", "krx:kospi", ""})
	if investorTargetIDs(got) != "krx:kospi,krx:kospi200,krx:kosdaq" {
		t.Errorf("order/dedupe/skip wrong: %s", investorTargetIDs(got))
	}
	for id, tr := range investorCatalog {
		if id != tr.ID {
			t.Errorf("catalog key %s != ID %s", id, tr.ID)
		}
		if !investorTRs[tr.TrCd] {
			t.Errorf("catalog %s 의 tr_cd %s 가 라우팅 집합에 없다", id, tr.TrCd)
		}
		if id != tr.Venue+":"+tr.Market {
			t.Errorf("target id 는 {venue}:{market} 규약이다: %s -> %+v", id, tr)
		}
		switch tr.TrCd {
		case investorTRKRX:
			// BMT 는 접두/패딩 없는 업종코드 3자리.
			if len(tr.TrKey) != 3 || tr.TrKey != tr.Upcode || tr.Exchange != "K" || tr.Venue != "krx" {
				t.Errorf("BMT 규약 위반: %s -> %+v", id, tr)
			}
		case investorTRUnified:
			if tr.TrKey != "U"+tr.Upcode || tr.Exchange != "U" || tr.Venue != "unified" {
				t.Errorf("UBT tr_key 는 U+업종코드 4자리: %s -> %+v", id, tr)
			}
		case investorTRNXT:
			if tr.TrKey != "N"+tr.Upcode || tr.Exchange != "N" || tr.Venue != "nxt" {
				t.Errorf("NBT tr_key 는 N+업종코드 4자리: %s -> %+v", id, tr)
			}
		}
	}
}

// **기본값 고정**: 아무 env 도 주지 않은 배포가 무엇을 등록하는지 한 곳에 못 박는다.
// 이 문자열이 바뀌면 무설정 배포의 동작이 바뀌므로, 바꿀 때는 근거(스펙 문언 또는
// 장중 실측)를 investor.go 주석에 남기고 이 테스트를 함께 고쳐야 한다.
//
// 2026-08-03 정규장 실측으로 U301/N001/N301 이 확정 승격돼 3종 → 6종이 됐다.
// 그래도 불변식은 그대로다: **기본 타깃에는 미검증 후보가 절대 섞이지 않는다**.
func TestDefaultInvestorTargetsUnchanged(t *testing.T) {
	const want = "krx:kospi,krx:kosdaq,unified:kospi,unified:kosdaq,nxt:kospi,nxt:kosdaq"
	if defaultInvestorTargets != want {
		t.Fatalf("기본 타깃 문자열이 바뀌었다: %q want %q", defaultInvestorTargets, want)
	}
	def := SelectInvestorTargets(csv(defaultInvestorTargets))
	if investorTargetIDs(def) != want {
		t.Fatalf("default targets = %s", investorTargetIDs(def))
	}
	// KP200 은 확정 코드지만 소비층이 없어 기본에서 뺀다 — "확정 == 기본 활성"이 아니다.
	for _, tr := range def {
		if tr.ID == "krx:kospi200" {
			t.Errorf("krx:kospi200 은 기본 타깃이 아니다(계약서 §1.2): %+v", tr)
		}
		if tr.Unverified {
			t.Errorf("기본 타깃에 미검증 후보가 섞였다: %+v", tr)
		}
	}
	if got := investorUnverifiedIDs(def); got != "" {
		t.Errorf("기본 선택의 미검증 경고 대상이 있으면 안 된다: %q", got)
	}
}

// 승격 결과 고정: 카탈로그 전 항목이 확정(Unverified 없음)이고, 2026-08-03 정규장
// 실측으로 올라온 3종의 정의(tr_cd/tr_key/exchange)가 관측한 그 값 그대로여야 한다.
// tr_key 가 틀어지면 실측 근거가 가리키는 스트림과 다른 것을 등록하게 된다.
func TestInvestorCatalogAllConfirmed(t *testing.T) {
	promoted := map[string]struct{ trCd, trKey, exchange string }{
		"unified:kosdaq": {investorTRUnified, "U301", "U"},
		"nxt:kospi":      {investorTRNXT, "N001", "N"},
		"nxt:kosdaq":     {investorTRNXT, "N301", "N"},
	}
	for id, w := range promoted {
		tr, ok := investorCatalog[id]
		if !ok {
			t.Fatalf("승격 타깃 %s 가 카탈로그에서 사라졌다", id)
		}
		if tr.TrCd != w.trCd || tr.TrKey != w.trKey || tr.Exchange != w.exchange {
			t.Errorf("%s 정의가 실측 근거와 다르다: %+v want %+v", id, tr, w)
		}
	}
	for id, tr := range investorCatalog {
		if tr.Unverified {
			t.Errorf("현재 카탈로그에 미검증 항목이 있으면 안 된다: %s -> %+v", id, tr)
		}
	}
}

// 미검증(Unverified) 메커니즘 **자체는 남긴다** — 지금은 후보가 없지만, 다음 후보를
// 카탈로그에 등재하는 순간 코드 변경 없이 (1) 기본값 비편입 (2) env 명시로만 등록
// (3) 기동 시 1회 경고가 그대로 동작해야 한다. 그 경로가 살아 있는지 합성 타깃으로
// 확인한다(카탈로그를 건드리지 않으므로 기본 동작에는 영향 없음).
func TestInvestorUnverifiedMechanismRemains(t *testing.T) {
	cand := InvestorTarget{
		ID: "nxt:kospi200", TrCd: investorTRNXT, TrKey: "N101",
		Exchange: "N", Venue: "nxt", Market: "kospi200", Upcode: "101", Unverified: true,
	}
	confirmed := investorCatalog["krx:kospi"]
	if warn := investorUnverifiedIDs([]InvestorTarget{confirmed, cand}); warn != "nxt:kospi200(NBT N101)" {
		t.Errorf("미검증 경고 목록=%q (tr_cd/tr_key 가 함께 보여야 장중 확인이 가능하다)", warn)
	}
	if warn := investorUnverifiedIDs([]InvestorTarget{confirmed}); warn != "" {
		t.Errorf("확정 타깃만 있으면 경고 대상이 없어야 한다: %q", warn)
	}
}

// 전용 샤드는 자기 타깃만 등록하고, 심볼 샤드의 등록 목록은 그대로여야 한다(회귀 차단).
func TestInvestorShardRegistrationsAreIsolated(t *testing.T) {
	cfg := Config{
		WSURL: "wss://example/websocket", RegisterIntervalM: 30, FeedMode: "unified",
		Subscribe: []string{"trade", "quote", "vi"}, MarketStatus: true,
		InvestorValueScale: 1, InvestorVolumeScale: 1,
	}
	targets := SelectInvestorTargets(csv(defaultInvestorTargets))
	inv := NewInvestorShard(9, cfg, "tok", targets, nil, func() string { return "정규장" })

	subs := inv.registrations()
	if len(subs) != len(targets) {
		t.Fatalf("investor shard registrations = %d want %d (%+v)", len(subs), len(targets), subs)
	}
	want := map[string]string{
		"BMT|001":  "krx:kospi",
		"BMT|301":  "krx:kosdaq",
		"UBT|U001": "unified:kospi",
		"UBT|U301": "unified:kosdaq",
		"NBT|N001": "nxt:kospi",
		"NBT|N301": "nxt:kosdaq",
	}
	for _, s := range subs {
		if _, ok := want[s.TrCd+"|"+s.TrKey]; !ok {
			t.Errorf("unexpected registration %+v", s)
		}
	}
	for key, id := range want {
		if got, ok := inv.investorByKey[key]; !ok || got.ID != id {
			t.Errorf("investorByKey[%s] = %+v want %s", key, got, id)
		}
	}
	if inv.investorValueScale != 1 || inv.investorVolumeScale != 1 {
		t.Errorf("scale wiring wrong: %d/%d", inv.investorValueScale, inv.investorVolumeScale)
	}

	// system 샤드(shard 0)는 계좌 통보 + 심볼 구독 + JIF 를 등록한다 — 투자자 TR 이
	// 새어 들어가면 회귀다.
	sym := NewShard(0, cfg, "tok", []Symbol{{Shcode: "005930", Market: "kospi"}}, nil, func() string { return "정규장" }, true)
	sym.quotes.setLive("kr:005930", true) // LS 호가 방식 B: the orderbook comes with a live bot
	symSubs := sym.registrations()
	if len(symSubs) != len(lsAccountTROrder)+5 || symSubs[0] != (Sub{"SC1", ""}) || symSubs[1] != (Sub{"AS1", ""}) { // 16 account notices + trade + quote + vi + JIF + MK2
		t.Fatalf("symbol shard registrations changed: %+v", symSubs)
	}
	sawJIF := false
	for _, s := range symSubs {
		if investorTRs[s.TrCd] {
			t.Errorf("심볼 샤드에 투자자 TR 이 등록됨: %+v", s)
		}
		if s.TrCd == marketStatusTR {
			sawJIF = true
		}
	}
	if !sawJIF {
		t.Errorf("system 샤드의 JIF 등록이 사라짐: %+v", symSubs)
	}
	if len(sym.investors) != 0 || sym.investorByKey != nil {
		t.Errorf("심볼 샤드에 투자자 상태가 붙음: %+v", sym.investors)
	}
}

// env 로 부분집합을 지정하면 전용 샤드가 **그 타깃만** 등록하고, 프레임 라우팅 키
// (tr_cd|tr_key)도 지정한 값으로 잡혀야 한다 — 2026-08-03 정규장 실측이 밟은 경로가
// 이것이고(3축 동시 등록으로 합산 대조), 다음 후보 관측도 같은 경로를 쓴다.
// 심볼 샤드 등록 목록은 여전히 무관하다.
func TestInvestorShardRegistersSelectedTargetsOnly(t *testing.T) {
	cfg := Config{
		WSURL: "wss://example/websocket", RegisterIntervalM: 30, FeedMode: "unified",
		Subscribe: []string{"trade", "quote", "vi"}, MarketStatus: true,
		InvestorValueScale: 1, InvestorVolumeScale: 1,
	}
	targets := SelectInvestorTargets([]string{"krx:kospi", "nxt:kospi", "nxt:kosdaq", "unified:kosdaq"})
	inv := NewInvestorShard(9, cfg, "tok", targets, nil, func() string { return "NXT" })

	want := map[string]string{
		"BMT|001":  "krx:kospi",
		"NBT|N001": "nxt:kospi",
		"NBT|N301": "nxt:kosdaq",
		"UBT|U301": "unified:kosdaq",
	}
	subs := inv.registrations()
	if len(subs) != len(want) {
		t.Fatalf("registrations = %+v want %d건", subs, len(want))
	}
	for _, s := range subs {
		if _, ok := want[s.TrCd+"|"+s.TrKey]; !ok {
			t.Errorf("unexpected registration %+v", s)
		}
	}
	for key, id := range want {
		if got, ok := inv.investorByKey[key]; !ok || got.ID != id {
			t.Errorf("investorByKey[%s] = %+v want %s", key, got, id)
		}
	}
}

// NXT 후보 프레임 정규화 — venue/exchange 어휘가 nxt/N 으로 나가야 하고, ex_upcode 는
// 프레임 값(NBT 에는 이 필드가 있다)을 그대로 쓴다. 값 계산 경로는 BMT/UBT 와 동일하다.
func TestNormalizeInvestorNXTVenue(t *testing.T) {
	body := investorBody(t, investorFixtureUBT)
	body["ex_upcode"] = "N301"
	body["upcode"] = "301"
	snap := normalizeInvestor(investorCatalog["nxt:kosdaq"], body, "NXT", 100, 1)

	wantField(t, snap, "target", "nxt:kosdaq")
	wantField(t, snap, "venue", "nxt")
	wantField(t, snap, "exchange", "N")
	wantField(t, snap, "market", "kosdaq")
	wantField(t, snap, "tr_cd", "NBT")
	wantField(t, snap, "upcode", "301")
	wantField(t, snap, "ex_upcode", "N301")
	wantField(t, snap, "session", "NXT")
	wantField(t, snap, "net_value_individual", "-65500")
	wantField(t, snap, "net_check_value", "0")

	// ex_upcode 가 없는 프레임이면 exchange+upcode 로 합성한다(BMT 규약과 동일).
	delete(body, "ex_upcode")
	wantField(t, normalizeInvestor(investorCatalog["nxt:kosdaq"], body, "NXT", 100, 1), "ex_upcode", "N301")
}

// 시장 단위 TR 3종은 전부 **분류**된다(body.shcode 가 없어 codeFromFrame 을 타면 안
// 된다). 분류 != 등록이지만, 등록되는 타깃의 TR 이 분류에서 빠지면 그 프레임이
// 종목 경로로 새므로 기본 타깃 전수가 분류 집합 안에 있어야 한다.
func TestInvestorTRsRouteMarketWideFrames(t *testing.T) {
	for _, tr := range []string{investorTRKRX, investorTRUnified, investorTRNXT} {
		if !investorTRs[tr] {
			t.Fatalf("%s 가 시장 단위 라우팅 집합에 없다: %+v", tr, investorTRs)
		}
	}
	sawNXT := false
	for _, tr := range SelectInvestorTargets(csv(defaultInvestorTargets)) {
		if !investorTRs[tr.TrCd] {
			t.Errorf("기본 등록 타깃의 TR 이 분류 집합에 없다: %+v", tr)
		}
		if tr.TrCd == investorTRNXT {
			sawNXT = true
		}
	}
	// NBT 는 2026-08-03 승격으로 기본 등록에 들어왔다 — 분류 누락 시 회귀가 즉시 난다.
	if !sawNXT {
		t.Errorf("기본 등록에 NBT 가 없다(승격 회귀): %s", defaultInvestorTargets)
	}
}

// Redis 키/채널 계약(게이트웨이·프론트가 그대로 의존한다).
func TestInvestorRedisKeys(t *testing.T) {
	if got := investorKey("krx:kospi"); got != "md:investor:krx:kospi" {
		t.Errorf("investorKey=%q", got)
	}
	// 시계열 키는 거래일 스코프다 — 날짜가 없으면 전일 엔트리가 오늘 곡선이 된다.
	if got := investorSeriesKey("unified:kospi", "20260803"); got != "md:investor:unified:kospi:series:20260803" {
		t.Errorf("investorSeriesKey=%q", got)
	}
	if investorRawKey != "md:investor:raw" {
		t.Errorf("investorRawKey=%q", investorRawKey)
	}
	if investorRawChannel != "md:investor:raw-stream" {
		t.Errorf("investorRawChannel=%q", investorRawChannel)
	}
}

// 거래일은 KST 달력일이다. UTC 로 읽으면 09:00 KST 개장 프레임이 전일로 찍힌다(자정
// 이후 UTC 는 아직 전일 15:xx). 장 마감 후 프레임(16:46)도 같은 거래일이어야 한다.
func TestInvestorTradeDateIsKST(t *testing.T) {
	utc := time.Date(2026, 8, 3, 0, 30, 0, 0, time.UTC) // = 2026-08-03 09:30 KST
	if got := investorTradeDate(utc); got != "20260803" {
		t.Errorf("investorTradeDate(%s)=%q want 20260803", utc, got)
	}
	// 2026-08-03 16:46 KST = 07:46 UTC — 같은 거래일.
	if got := investorTradeDate(time.Date(2026, 8, 3, 7, 46, 0, 0, time.UTC)); got != "20260803" {
		t.Errorf("장 마감 후 프레임 거래일=%q want 20260803", got)
	}
	// 2026-08-03 23:30 UTC = 2026-08-04 08:30 KST — 다음 거래일로 넘어가야 한다.
	if got := investorTradeDate(time.Date(2026, 8, 3, 23, 30, 0, 0, time.UTC)); got != "20260804" {
		t.Errorf("KST 자정 이후 거래일=%q want 20260804", got)
	}
}

// 정규화 페이로드에는 거래일이 반드시 실린다 — 프레임의 tjjtime 에 날짜가 없어서
// 소비층이 전일 누적과 오늘 누적을 구분할 단서가 이것뿐이다(계약 §3.2).
func TestNormalizeInvestorCarriesTradeDate(t *testing.T) {
	snap := normalizeInvestor(investorCatalog["krx:kospi"], investorBody(t, investorFixtureBMT), "정규장", 100, 1)
	if got := snap["date"]; got != investorTradeDate(time.Now()) || len(got) != 8 {
		t.Errorf("date=%q want 현재 KST 거래일(YYYYMMDD)", got)
	}
}
