package main

import (
	"context"
	"log"
	"strconv"
	"strings"
	"time"
)

// 실시간 투자자 매매추이(시간대별투자자매매추이).
//
// BMT(KRX) / UBT(통합)는 종목이 아니라 **시장(업종) 단위** TR 이다. JIF(장운영정보)와
// 같은 성격이라 심볼 샤드에 섞지 않고 전용 소켓 1개(NewInvestorShard)에서만 등록한다.
// 기존 체결/호가/VI 샤드와 shard 0(JIF system)의 등록 목록은 한 줄도 바뀌지 않는다.
//
// 프레임은 **당일 누적 스냅샷**이다(구간 델타 아님). 같은 계열의 BM_/NBM/UBM 에만 있는
// 직전대비 필드(p_msval/p_msvol)가 BMT/NBT/UBT 에는 없다. 따라서 재연결로 몇 프레임을
// 놓쳐도 다음 프레임이 당일 누적 전체를 다시 주므로 갭 손실이 없다.
//
// 근거: docs/broker-apis/ls-sec-openapi-tr-field-spec.json 의 BMT/NBT/UBT 노드와
// docs/broker-apis/ls-sec-openapi-structure-and-functional-spec-ko.md §12.3~§12.5.

const (
	investorTRKRX     = "BMT" // 시간대별투자자매매추이 (KRX)
	investorTRUnified = "UBT" // (통합)시간대별투자자매매추이
	investorTRNXT     = "NBT" // (NXT)시간대별투자자매매추이 — 2026-08-03 정규장 실측으로 확정

	// 슬롯 수. BMT props 의 res_b 필드 86개 = tjjtime + upcode + 12슬롯 × 7필드
	// (tjjcode/msvolume/mdvolume/msvol/msvalue/mdvalue/msval). UBT/NBT 는 여기에
	// ex_upcode 가 더해져 87개다.
	investorSlots = 12

	// 기본 타깃 — **확정 tr_key 만**. 이 문자열을 바꾸면 아무 설정도 하지 않은 배포의
	// 기본 동작이 달라진다. 카탈로그에 후보(Unverified)를 등재해도 여기는 건드리지 않는다.
	//
	// 2026-08-03 정규장 실측으로 unified:kosdaq(UBT U301) / nxt:kospi(NBT N001) /
	// nxt:kosdaq(NBT N301)이 확정 승격돼 기본값에 들어왔다(근거는 investorCatalog 주석).
	// 등록은 총 6건 = 전용 소켓 1개의 등록 6회이고, LS 등록 예산(200건/5초)과는 무관하다.
	//
	// KP200(krx:kospi200, BMT 101)은 스펙상 확정 코드지만 데스크 수급 카드 소비층 밖이라
	// 카탈로그에만 두고 기본값에서는 뺀다(계약서 §1.2) — "확정 == 기본 활성"이 아니라
	// **소비층이 있는 확정 타깃만** 기본으로 켠다는 뜻이다.
	defaultInvestorTargets = "krx:kospi,krx:kosdaq,unified:kospi,unified:kosdaq,nxt:kospi,nxt:kosdaq"
)

// investorTRs classifies inbound 투자자 매매추이 프레임(시장 단위 — body.shcode 없음).
//
// 분류 != 등록이다. 등록은 investorCatalog + LS_FEED_INVESTOR_TARGETS 가 결정하고,
// 등록하지 않은 (tr_cd, tr_key) 프레임은 handleInvestorFrame 이 드롭한다. 분류에서
// 빠져 있으면 그 TR 프레임이 codeFromFrame 경로로 새어 tr_key 가 종목코드로 오인된다.
var investorTRs = map[string]bool{investorTRKRX: true, investorTRUnified: true, investorTRNXT: true}

// InvestorTarget 은 시장 단위 투자자 추이 구독 1건. Venue/Exchange 를 둘 다 들고 있는
// 이유: Venue 는 피드 어휘(md:* 키, LS_FEED_MARKET_MODE 와 같은 어휘), Exchange 는
// 조회형 t1602 의 exchgubun 축(소비층이 두 소스를 조인하는 키)이다.
type InvestorTarget struct {
	ID       string // "krx:kospi"
	TrCd     string // "BMT" | "UBT" | "NBT"
	TrKey    string // BMT 는 업종코드 3자리, UBT/NBT 는 접두 1 + 업종코드 3 (공백 패딩 없음)
	Exchange string // "K" | "N" | "U"
	Venue    string // "krx" | "nxt" | "unified"
	Market   string // "kospi" | "kosdaq" | "kospi200"
	Upcode   string // "001" | "301" | "101"
	// Unverified 는 "tr_key 가 스펙 열거가 아니라 **문서화된 규칙의 합성**"이라는 뜻이다.
	// 등록해도 되지만 **정규장 프레임 대조**로 확정되기 전까지는 등급을 올리지 않는다.
	// 기본 타깃(defaultInvestorTargets)에는 절대 넣지 않고, 운영자가
	// LS_FEED_INVESTOR_TARGETS 로 명시했을 때만 등록된다.
	//
	// **현재 이 표시가 붙은 타깃은 없다** — 마지막 후보 3종(U301/N001/N301)이
	// 2026-08-03 정규장 실측으로 확정 승격됐다. 그래도 메커니즘은 **남겨 둔다**:
	// 새 업종코드나 새 거래소 접두를 카탈로그에 올릴 때, 기본 동작을 한 줄도 바꾸지
	// 않은 채 관측만 켜는 유일한 통로이기 때문이다(승격 절차는 아래 카탈로그 주석).
	Unverified bool
}

// investorCatalog 는 등록 가능한 타깃 전부다. 확정/미검증을 Unverified 로 구분하고,
// **기본 등록 여부는 defaultInvestorTargets 가 따로 정한다**(카탈로그 등재 != 활성).
// 게이트웨이 허용목록·프론트 venue 매핑과 **함께** 갱신해야 하는 커플링 지점이다.
//
// **현재 카탈로그 7종은 전부 확정이다**(Unverified 항목 없음). 근거는 두 갈래다.
//
// (A) 스펙 문언(계약서 §1.1) — 스펙에 tr_key 가 문자 그대로 있다:
//
//	krx:kospi/krx:kosdaq/krx:kospi200 — BMT req_b tr_key description 에
//	  "001 : 코스피 / 101 : KP200 / 301 : 코스닥" 이 열거돼 있다.
//	unified:kospi — UBT reqExample tr_key="U001" + resExample body.ex_upcode="U001",
//	  body.upcode="001" 로 실증된다.
//
// (B) 장중 프레임 실측 — unified:kosdaq(UBT U301) / nxt:kospi(NBT N001) /
// nxt:kosdaq(NBT N301)의 승격 근거다. 이 셋의 tr_key 는 스펙 열거가 아니라 UBT
// "U + 업종코드" / NBT "N + 업종코드" 라는 **접두 규약**과 BMT description 의 **업종코드
// 열거**(001 코스피 / 301 코스닥, t1602 upcode 도 동일)를 합성한 값이었다. "합성 가능"과
// "실제 서비스됨"은 다른 명제라 실측 전까지 Unverified 였고, 아래 관측으로 확정됐다.
//
// 관측: 2026-08-03 09:03:25~09:11 KST 정규장, scripts/ls-investor-trkey-verify.py
// (등록/해제만·주문 없음).
//
//	(B-1) 8분 프레임 수 — 대조군 BMT 001 16프레임 / UBT U301 16 / NBT N001 16 /
//	  NBT N301 16 / NBT N003 16. **대조군 BMT 001 이 같은 시각 살아 있으므로 대조가
//	  성립한다**(프리마켓 관측의 한계였던 "대조군 침묵" 해소). 전 키가 body.ex_upcode 로
//	  등록 키를 그대로 에코했고, 제로섬(개인+외인계+기관계+기타법인+국가) 잔차는
//	  0~1(반올림), 주체코드는 12종(0000~0008,0011,0017,0018) 정상이었다.
//	  **NBT N003 은 프레임이 정상인데도 카탈로그에 넣지 않았다** — 업종코드 003 이
//	  BMT description 열거표(001 코스피 / 101 KP200 / 301 코스닥)에 없어 **대상 업종이
//	  무엇인지 자체가 불명**이기 때문이다(대조 문서 §12.5 "남은 미확정"). 프레임이
//	  온다는 것과 그 프레임을 어느 시장 카드에 실을지 아는 것은 다른 명제다.
//	(B-2) 통합 합산 검증 — 코스닥 3축(UBT U301 / BMT 301 / NBT N301)을 동시 등록해
//	  같은 tjjtime=09133001 프레임끼리 대조하면 **12개 주체 전부에서
//	  U301 == BMT 301 + N301** 이 정확히 일치하고 U301 == N301 은 거짓이다
//	  (개인 0008: 820 + 646 = 1466 / 외인계 0017: -311 + -600 = -911 /
//	  기관계 0018: -516 + -37 = -553). 즉 U301 은 NXT 값만 싣는 **가짜 통합이 아니라
//	  진짜 합산 스트림**이다. 프리마켓에서 U301 과 N301 이 동일했던 것은 그 시간대
//	  KRX 기여분이 0 이었기 때문으로 해석이 확정됐다. 통합 키가 NXT 를 KRX 로도, KRX 를
//	  통합으로도 대체하지 않으므로 CLAUDE.md 규칙 12 저촉 없음.
//
// **등록 ack 로는 검증할 수 없다**(2026-08-03 실계정 실측): U301/N001/N301 은 물론
// U999·N999·BMT 999·X001·ZZZZ·빈 키까지 전부 rsp_cd=00000("정상처리되었습니다")이 온다.
// 즉 ack 는 "요청을 접수했다"는 뜻일 뿐 그 키가 데이터를 준다는 증거가 아니다. 유일한
// 검증은 **장중 프레임 관측**이고, 프레임이 안 오면 "조용한 빈 스트림"으로 기각한다
// (계약서 §1.3). 이건 승격이 끝난 지금도 **다음 후보에 그대로 적용되는 절차**다.
//
// 새 후보 추가 절차(위 실측이 밟은 경로 그대로): 카탈로그에 Unverified: true 로 등재
// → defaultInvestorTargets 는 건드리지 않음 → LS_FEED_INVESTOR_TARGETS 로만 켜서
// 정규장 관측(대조군 동시 등록 + 합산/에코/제로섬 대조) → 통과하면 Unverified 제거 +
// 기본값 편입 + 게이트웨이 허용목록 이동을 함께 한다.
var investorCatalog = map[string]InvestorTarget{
	"krx:kospi":     {ID: "krx:kospi", TrCd: investorTRKRX, TrKey: "001", Exchange: "K", Venue: "krx", Market: "kospi", Upcode: "001"},
	"krx:kosdaq":    {ID: "krx:kosdaq", TrCd: investorTRKRX, TrKey: "301", Exchange: "K", Venue: "krx", Market: "kosdaq", Upcode: "301"},
	"krx:kospi200":  {ID: "krx:kospi200", TrCd: investorTRKRX, TrKey: "101", Exchange: "K", Venue: "krx", Market: "kospi200", Upcode: "101"},
	"unified:kospi": {ID: "unified:kospi", TrCd: investorTRUnified, TrKey: "U001", Exchange: "U", Venue: "unified", Market: "kospi", Upcode: "001"},

	// ↓ 2026-08-03 정규장 실측(위 (B))으로 확정 승격. 기본 활성이다.
	"unified:kosdaq": {ID: "unified:kosdaq", TrCd: investorTRUnified, TrKey: "U301", Exchange: "U", Venue: "unified", Market: "kosdaq", Upcode: "301"},
	"nxt:kospi":      {ID: "nxt:kospi", TrCd: investorTRNXT, TrKey: "N001", Exchange: "N", Venue: "nxt", Market: "kospi", Upcode: "001"},
	"nxt:kosdaq":     {ID: "nxt:kosdaq", TrCd: investorTRNXT, TrKey: "N301", Exchange: "N", Venue: "nxt", Market: "kosdaq", Upcode: "301"},
}

// investorFieldByCode 는 투자자코드 → 정규화 필드명. 필드명은 core-engine 의
// InvestorBreakdown JSON 이름과 1:1 이라 조회형 t1602 응답과 같은 키로 섞어 쓸 수 있다.
//
// **슬롯 인덱스 고정 배열 금지**: props 의 슬롯 라벨은 신뢰하지 않는다. BMT props 는
// tjjcode10 을 "선물업자"라 적었지만 resExample 값은 "0011"이고 t1602/t1621 은 0011 을
// 국가로 정의한다(props 라벨 오기). 반드시 tjjcodeN 의 **값**으로 매핑한다.
//
// 함정: ls_rest.rs 의 t1702 파서는 외인계를 tjj0016, 기타계를 tjj0017 에서 읽는다.
// 그건 t1702 전용 필드 배치이고, 실시간 계열의 코드 0017 은 **외인계**다(t1602
// jjcode_17 / t1665 sv_17). t1702 파서를 근거로 뒤집지 말 것.
var investorFieldByCode = map[string]string{
	"0000": "private_fund",         // 사모펀드
	"0001": "securities",           // 증권(금융투자)
	"0002": "insurance",            // 보험
	"0003": "invest_trust",         // 투신
	"0004": "bank",                 // 은행
	"0005": "merchant_bank",        // 종금
	"0006": "pension_fund",         // 기금
	"0007": "other_corp",           // 기타(기타법인)
	"0008": "individual",           // 개인
	"0009": "foreign_registered",   // 등록외국인
	"0010": "foreign_unregistered", // 미등록외국인
	"0011": "state_org",            // 국가/지자체
	"0017": "foreign_total",        // 외인계(등록+미등록)
	"0018": "institution_total",    // 기관계
	"0099": "other_total",          // 기타계(기타+국가)
}

// investorTotalCodes 는 시장 총계를 이루는 주체 5종이다. 이 합이 제로섬(0)이고
// (개인 + 외인계 + 기관계 + 기타법인 + 국가), 매수/매도 합이 시장 총 거래대금·거래량이
// 된다. 기관 세부(0000~0006)는 기관계 0018 에 이미 포함돼 있어 중복 합산하지 않는다.
var investorTotalCodes = map[string]bool{"0008": true, "0017": true, "0018": true, "0007": true, "0011": true}

// investorFieldForCode 는 §2.2 매핑을 돌려준다. 미상 코드는 빈 문자열.
func investorFieldForCode(code string) string {
	return investorFieldByCode[strings.TrimSpace(code)]
}

// SelectInvestorTargets 는 csv 로 받은 target id 를 카탈로그에서 해석한다. 카탈로그에
// 없는 id 는 경고 후 skip 한다 — 추측한 tr_key 를 등록하지 않기 위함(계약서 §1.1).
//
// 미검증 후보(Unverified)가 섞여 있으면 **기동 시 1줄** 경고를 남긴다(선택 시점 =
// 샤드 구성 시점). 프레임마다가 아니라 여기서 한 번만 찍는 이유는 handleInvestorFrame
// 의 warnOnce 와 같다 — 로그 폭주 금지.
//
// 현재 카탈로그에 Unverified 항목이 없어 이 경고는 뜨지 않는다. 경로를 지우지 않는
// 이유는 다음 후보 때문이다 — 후보를 등재하는 순간 아무 코드 변경 없이 다시 동작한다.
func SelectInvestorTargets(ids []string) []InvestorTarget {
	out := make([]InvestorTarget, 0, len(ids))
	seen := map[string]bool{}
	for _, raw := range ids {
		id := strings.ToLower(strings.TrimSpace(raw))
		if id == "" || seen[id] {
			continue
		}
		t, ok := investorCatalog[id]
		if !ok {
			log.Printf("investor target %q not in catalog (LS tr_key 미확정) — skipped", id)
			continue
		}
		seen[id] = true
		out = append(out, t)
	}
	if unverified := investorUnverifiedIDs(out); unverified != "" {
		log.Printf("investor target 미검증 — 장중 프레임 확인 필요 [%s]: "+
			"등록 ack(rsp_cd=00000)는 tr_key 유효성을 검증하지 않는다(없는 키도 00000). "+
			"정규장 10분 안에 프레임이 없으면 조용한 빈 스트림으로 보고 되돌릴 것", unverified)
	}
	return out
}

// investorTargetIDs 는 로그용 target id 목록.
func investorTargetIDs(targets []InvestorTarget) string {
	ids := make([]string, 0, len(targets))
	for _, t := range targets {
		ids = append(ids, t.ID)
	}
	return strings.Join(ids, ",")
}

// investorUnverifiedIDs 는 선택된 타깃 중 미검증 후보만 모은다(경고 로그용). 없으면 "".
func investorUnverifiedIDs(targets []InvestorTarget) string {
	ids := make([]string, 0, len(targets))
	for _, t := range targets {
		if t.Unverified {
			ids = append(ids, t.ID+"("+t.TrCd+" "+t.TrKey+")")
		}
	}
	return strings.Join(ids, ",")
}

// investorLabel 은 LS 원문 수신시간(tjjtime, 8자리 "HHMMSS"+2)에서 "HH:MM" 라벨을
// 만든다 — 조회형 t1602 의 label 과 같은 규약이라 두 소스를 같은 시계열에 합칠 수 있다.
// 뒤 2자리 의미(1/100초 vs 시퀀스)는 미확정이라 앞 6자리만 의미 있는 값으로 취급한다.
//
// 만들 수 없으면 **빈 문자열**이다. 길이만 보고 잘라내면 "abcd1234" 같은 프레임이
// "ab:cd" 라는 그럴듯한 라벨로 통과해 소비층 시계열 버킷(프론트 investor.ts 는 label 이
// 비었을 때만 건너뛴다)에 쓰레기 축이 생긴다. 그래서 잘라낸 결과를 investorLabelValid
// 로 한 번 더 본다. 원문 tjjtime 은 스냅샷의 "time" 필드에 그대로 남아 진단은 가능하다.
func investorLabel(tjjtime string) string {
	t := strings.TrimSpace(tjjtime)
	if len(t) < 4 {
		return ""
	}
	label := t[0:2] + ":" + t[2:4]
	if !investorLabelValid(label) {
		return ""
	}
	return label
}

// investorLabelValid 는 라벨을 시계열 x축("분당 1건")으로 쓸 수 있는지 본다 —
// "HH:MM" 5바이트, 숫자 4개, HH<=23 / MM<=59. 시계열 append 여부(redisbus.go
// PublishInvestor)와 경고 로그(handleInvestorFrame)가 같은 판정을 쓰도록 한 곳에 둔다.
func investorLabelValid(label string) bool {
	if len(label) != 5 || label[2] != ':' {
		return false
	}
	for _, i := range []int{0, 1, 3, 4} {
		if label[i] < '0' || label[i] > '9' {
			return false
		}
	}
	hh := int(label[0]-'0')*10 + int(label[1]-'0')
	mm := int(label[3]-'0')*10 + int(label[4]-'0')
	return hh <= 23 && mm <= 59
}

// investorTradeDate 는 KST 거래일("YYYYMMDD")이다. BMT/UBT 는 KRX/통합 시장 TR 이라
// 야간 세션이 없고, 프레임은 그 KST 달력일의 당일 누적이다 — 그래서 수신 시각의 KST
// 날짜가 곧 거래일이다(장 마감 후 16:46 프레임도 같은 날).
//
// 프레임 자체에는 날짜가 없다(tjjtime 은 "HHMMSS"+2). 소비층이 전일 누적을 오늘 곡선으로
// 그리지 않으려면 이 값이 페이로드·키 양쪽에 있어야 한다 — 분봉(candles.go)은 엔트리마다
// 절대 ts 를 들고 있어 필요 없던 축이다.
func investorTradeDate(t time.Time) string {
	return t.In(kstZone).Format("20060102")
}

// unknownInvestorCodes 는 프레임 슬롯 중 매핑표(§2.2)에 없는 투자자코드를 돌려준다.
// 호출자는 이걸로 1회 경고만 남기고 해당 슬롯은 드롭한다(로그 폭주 금지).
func unknownInvestorCodes(body map[string]any) []string {
	var out []string
	for i := 0; i < investorSlots; i++ {
		code := strings.TrimSpace(toStr(body["tjjcode"+strconv.Itoa(i)]))
		if code == "" || investorFieldForCode(code) != "" {
			continue
		}
		out = append(out, code)
	}
	return out
}

// normalizeInvestor turns a BMT/UBT frame body into the bus snapshot fields.
//
// 단위: 2026-09-02 장중 3-leg 대조(원 UBT → Redis snapshot → 같은 시각 t1602)에서
// BMT/NBT/UBT의 msval 원문이 모두 t1602의 백만원 값과 허용오차 1 이내로 일치했다.
// 따라서 금액은 valueScale=1(기본)로 보존하고 수량도 volumeScale=1로 보존한다.
// 배율 필드는 삭제하지 않는다: env 교정 경로와 기존 Redis entry 판별을 위해
// value_scale/volume_scale을 계속 전달하며, 프런트는 이를 읽어 legacy ×100 entry를
// canonical 원값으로 복원한다. 실측 fixture는 testdata/investor_value_scale_3leg_20260902.json.
//
// 순매수는 재계산하지 않고 msvolN/msvalN 을 그대로 쓴다 — 스펙 예시 36슬롯 전수에서
// ms* - md* == ms*N 이 |Δ|<=1(독립 반올림)로 성립해 차분 재계산은 오차만 만든다.
func normalizeInvestor(t InvestorTarget, body map[string]any, sessionLabel string, valueScale, volumeScale int64) map[string]string {
	tjjtime := strings.TrimSpace(toStr(body["tjjtime"]))

	upcode := strings.TrimSpace(toStr(body["upcode"]))
	if upcode == "" {
		upcode = t.Upcode
	}
	// ex_upcode 는 NBT/UBT 에만 있는 필드다(BMT props 에는 없음). BMT 는
	// exchange + upcode 로 합성한다 — 조회형 t1602 res_b 의 ex_upcode 정의
	// (exchgubun + upcode)와 같은 모양이라 소비층이 그대로 조인할 수 있다.
	exUpcode := strings.TrimSpace(toStr(body["ex_upcode"]))
	if exUpcode == "" {
		exUpcode = t.Exchange + upcode
	}

	snap := map[string]string{
		"kind":      "investor",
		"target":    t.ID,
		"venue":     t.Venue,
		"exchange":  t.Exchange,
		"market":    t.Market,
		"tr_cd":     t.TrCd,
		"upcode":    upcode,
		"ex_upcode": exUpcode,
		// date 는 거래일(KST YYYYMMDD). 프레임의 tjjtime 에는 날짜가 없어서 소비층이
		// 전일 누적과 오늘 누적을 구분할 단서가 이것뿐이다.
		"date":         investorTradeDate(time.Now()),
		"time":         tjjtime,
		"label":        investorLabel(tjjtime),
		"session":      sessionLabel,
		"recv_ts":      strconv.FormatInt(time.Now().UnixMilli(), 10),
		"value_unit":   "백만원",
		"volume_unit":  "천주",
		"value_scale":  strconv.FormatInt(valueScale, 10),
		"volume_scale": strconv.FormatInt(volumeScale, 10),
	}

	codes := make([]string, 0, investorSlots)
	var buyValue, sellValue, buyVolume, sellVolume, netCheck int64
	for i := 0; i < investorSlots; i++ {
		si := strconv.Itoa(i)
		code := strings.TrimSpace(toStr(body["tjjcode"+si]))
		if code == "" {
			continue
		}
		codes = append(codes, code)
		field := investorFieldForCode(code)
		if field == "" {
			// 미상 코드는 드롭한다(호출자가 unknownInvestorCodes 로 1회 경고).
			continue
		}
		netValue := toInt(body["msval"+si]) * valueScale
		netVolume := toInt(body["msvol"+si]) * volumeScale
		snap["net_value_"+field] = strconv.FormatInt(netValue, 10)
		snap["net_volume_"+field] = strconv.FormatInt(netVolume, 10)
		if !investorTotalCodes[code] {
			continue
		}
		buyValue += toInt(body["msvalue"+si]) * valueScale
		sellValue += toInt(body["mdvalue"+si]) * valueScale
		buyVolume += toInt(body["msvolume"+si]) * volumeScale
		sellVolume += toInt(body["mdvolume"+si]) * volumeScale
		netCheck += netValue
	}

	snap["slot_codes"] = strings.Join(codes, ",")
	snap["total_buy_value"] = strconv.FormatInt(buyValue, 10)
	snap["total_sell_value"] = strconv.FormatInt(sellValue, 10)
	snap["total_buy_volume"] = strconv.FormatInt(buyVolume, 10)
	snap["total_sell_volume"] = strconv.FormatInt(sellVolume, 10)
	// 제로섬 자가진단: 개인+외인계+기관계+기타법인+국가 순매수 합은 0 근방이어야 한다.
	// 크게 벗어나면 슬롯 누락이나 매핑 오류 신호다(값 계산에는 쓰지 않는다).
	snap["net_check_value"] = strconv.FormatInt(netCheck, 10)
	return snap
}

// handleInvestorFrame routes one BMT/UBT frame to its registered target and publishes
// the normalized snapshot. 등록하지 않은 (tr_cd, tr_key) 프레임은 드롭한다 — 다른 시장
// 값으로 덮어쓰지 않기 위함(CLAUDE.md 규칙 12).
func (s *Shard) handleInvestorFrame(ctx context.Context, trCd string, header, body map[string]any) {
	// 등록 tr_key 에코는 header.tr_key 로 오고, NBT/UBT 는 body.ex_upcode 로도 온다.
	// BMT 는 ex_upcode 가 없으므로 header.tr_key → body.upcode 순으로 떨어뜨린다.
	key := strings.TrimSpace(toStr(body["ex_upcode"]))
	if key == "" {
		key = strings.TrimSpace(toStr(header["tr_key"]))
	}
	if key == "" {
		key = strings.TrimSpace(toStr(body["upcode"]))
	}
	t, ok := s.investorByKey[trCd+"|"+key]
	if !ok {
		s.warnOnce("route:"+trCd+"|"+key,
			"shard %d: 등록하지 않은 투자자 추이 프레임 드롭 (tr_cd=%s tr_key=%q)", s.id, trCd, key)
		return
	}
	for _, code := range unknownInvestorCodes(body) {
		s.warnOnce("code:"+code,
			"shard %d: 미상 투자자코드 %s (target=%s) — 해당 슬롯 드롭", s.id, code, t.ID)
	}
	snap := normalizeInvestor(t, body, s.sessionLabel(), s.investorValueScale, s.investorVolumeScale)
	if !investorLabelValid(snap["label"]) {
		// 시계열 append 는 PublishInvestor 가 건너뛴다(스냅샷은 갱신). 원인 진단용으로
		// 타깃당 1회만 남긴다 — 한 샤드의 등록 타깃 수가 상한이고, 프레임마다 찍으면
		// 초당 로그 폭주가 된다(미상 코드 경고와 같은 warnOnce 패턴).
		s.warnOnce("label:"+t.ID,
			"shard %d: 투자자 추이 label 산출 실패 (target=%s tjjtime=%q) — 시계열 append 생략, 스냅샷만 갱신",
			s.id, t.ID, snap["time"])
	}
	if err := s.bus.PublishInvestor(ctx, snap, body); err == nil {
		s.invticks.Add(1)
	}
}

// warnOnce logs a warning at most once per key for this shard. receive() 는 샤드당
// 단일 goroutine 이라 잠금 없이 안전하다.
func (s *Shard) warnOnce(key, format string, args ...any) {
	if s.warned == nil {
		s.warned = map[string]bool{}
	}
	if s.warned[key] {
		return
	}
	s.warned[key] = true
	log.Printf(format, args...)
}
