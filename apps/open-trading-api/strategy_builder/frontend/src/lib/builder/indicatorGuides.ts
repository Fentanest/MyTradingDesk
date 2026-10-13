import type { IndicatorCategory, IndicatorDefinition } from "@/types/builder";

export interface IndicatorGuide {
  meaning: string;
  judgment: string[];
  examples: string[];
  outputNotes?: Record<string, string>;
}

const OUTPUT_NOTE_FALLBACKS: Record<string, string> = {
  value: "이 지표의 대표 계산값입니다. 가장 먼저 비교 조건에 넣어보는 기본 출력입니다.",
  signal: "대표값을 한 번 더 평활한 보조선입니다. 본선과의 교차나 벌어짐을 볼 때 씁니다.",
  histogram: "대표값과 시그널선의 차이입니다. 힘이 커지는지 약해지는지 보기 좋습니다.",
  upper: "상단 경계선입니다. 상단 돌파는 강한 확장, 상단 되밀림은 과열 해소로 해석하는 경우가 많습니다.",
  lower: "하단 경계선입니다. 하단 이탈은 약세 확장, 하단 복귀는 과매도 반등으로 해석하는 경우가 많습니다.",
  middle: "기준 중심선입니다. 추세 지지/이탈 기준으로 가장 자주 씁니다.",
  k: "가장 민감한 빠른 선입니다. 먼저 꺾이고 먼저 교차하는 편이라 초기 신호 확인에 씁니다.",
  d: "빠른 선을 한 번 더 다듬은 느린 선입니다. %K와의 교차 확인용으로 자주 씁니다.",
  bull: "강세 조건이 충족되면 1에 가까운 값으로 보는 출력입니다. 보통 `> 0.5`로 판정합니다.",
  bear: "약세 조건이 충족되면 1에 가까운 값으로 보는 출력입니다. 보통 `> 0.5`로 판정합니다.",
  active: "복합 필터가 활성 상태인지 보여주는 출력입니다. 보통 `> 0.5`를 통과 조건으로 씁니다.",
  score: "내부 점수 합계입니다. 경계값 바로 위인지, 여유 있게 통과했는지 구분할 때 씁니다.",
  high: "상단/고점 기준값입니다. 돌파 기준선이나 저항선으로 자주 씁니다.",
  low: "하단/저점 기준값입니다. 이탈 기준선이나 지지선으로 자주 씁니다.",
  mid: "상단과 하단의 중간 기준선입니다. 되돌림 관리 기준으로 쓰기 좋습니다.",
  range_pct: "해당 구간 폭을 비율로 환산한 값입니다. 수렴/확산 강도를 볼 때 씁니다.",
  allow_entry: "지금 시각에 신규 진입을 허용하는지 보여줍니다. 보통 `> 0.5`로 진입 게이트에 둡니다.",
  force_exit: "강제 청산 시각에 도달했는지 보여줍니다. 보통 `> 0.5`면 청산 조건으로 연결합니다.",
  overnight_allowed: "오버나잇 보유 허용 여부입니다. 장마감 전 강제 정리 전략인지 판단할 때 씁니다.",
  trail_level: "현재 청산 기준 가격선입니다. 종가가 이 값을 깰 때 정리하는 식으로 많이 씁니다.",
  inhibit_exit: "강한 추세라 일반 청산을 잠시 미루라는 신호입니다. 단독보다 다른 청산 조건의 보조 필터로 씁니다.",
  allow_exit: "청산을 허용하는 상태인지 보여줍니다. 적응형 청산 로직과 함께 자주 묶습니다.",
  overheat_exit: "과열 해소 청산을 허용하는 신호입니다. 급등 뒤 고점 분할청산 확인용으로 좋습니다.",
  bull_mode: "강세 보호 모드 여부입니다. 트레일 폭을 넓혀 추세를 더 오래 따라갈 때 씁니다.",
  trail_pct: "현재 적용 중인 트레일 비율 자체입니다. 디버깅이나 상태 관찰용으로 좋습니다.",
  plus_di: "상승 방향 힘입니다. `-DI`보다 높으면 매수 쪽 힘이 우세하다고 해석합니다.",
  minus_di: "하락 방향 힘입니다. `+DI`보다 높으면 매도 쪽 힘이 우세하다고 해석합니다.",
  plus_vi: "상승 방향 볼텍스 선입니다. 하락선보다 위로 올라오면 추세 전환 신호로 보는 경우가 많습니다.",
  minus_vi: "하락 방향 볼텍스 선입니다. 상승선보다 위면 약세 압력이 더 강하다고 봅니다.",
  tenkan: "일목 전환선입니다. 단기 균형과 속도를 봅니다.",
  kijun: "일목 기준선입니다. 더 느린 중심선으로 지지/저항 기준으로 자주 씁니다.",
  senkou_a: "선행스팬 A입니다. 구름대 상단/하단 판단에 씁니다.",
  senkou_b: "선행스팬 B입니다. 더 느린 구름대 기준선입니다.",
  chikou: "후행스팬입니다. 현재 가격과 과거 가격 위치 관계를 볼 때 씁니다.",
};

function categoryGuide(indicator: IndicatorDefinition): IndicatorGuide {
  const baseOutput = indicator.outputs[0]?.id ?? "value";
  const byCategory: Record<IndicatorCategory, IndicatorGuide> = {
    moving_average: {
      meaning: `${indicator.nameKo}은(는) 가격의 평균선을 만들어 추세 방향과 지지/저항 중심을 보게 해줍니다.`,
      judgment: [
        "가격이 평균선 위에 오래 머물면 상승 추세, 아래에 오래 머물면 하락 추세로 보는 출발점이 됩니다.",
        "짧은 기간선이 긴 기간선을 위로 돌파하면 추세 강화, 아래로 이탈하면 약화 신호로 해석하는 경우가 많습니다.",
        "단독 진입보다 거래량·오실레이터와 함께 쓰면 횡보 구간의 가짜 신호를 줄이기 쉽습니다.",
      ],
      examples: [
        `추세 확인: close > ${baseOutput === "value" ? indicator.id : `${indicator.id}.${baseOutput}`}`,
        "배열 확인: ema5 > ema20 && ema20 > ema60",
        "재돌파 확인: close > ema20 && close[1] <= ema20[1]",
      ],
    },
    oscillator: {
      meaning: `${indicator.nameKo}은(는) 속도와 과열/침체 정도를 압축해서 보여주는 오실레이터 계열입니다.`,
      judgment: [
        "상단 극단 구간은 과열, 하단 극단 구간은 과매도로 읽는 경우가 많지만 추세장에서는 오래 머물 수 있습니다.",
        "단순 절대값보다 이전 봉 대비 꺾임, 시그널선 교차, 가격과의 다이버전스를 함께 보는 편이 안정적입니다.",
        "강한 추세 필터 없이 오실레이터만 단독으로 쓰면 역추세 진입이 잦아질 수 있습니다.",
      ],
      examples: [
        "반등 감시: rsi < 30",
        "모멘텀 재개: macd_histogram > macd_histogram[1]",
        "교차 확인: stoch_k > stoch_d && stoch_k[1] <= stoch_d[1]",
      ],
    },
    trend: {
      meaning: `${indicator.nameKo}은(는) 추세의 방향, 지속성, 강도 중 하나 이상을 정리해서 보여주는 추세 계열입니다.`,
      judgment: [
        "이 그룹은 방향보다 강도 필터 역할이 중요한 경우가 많습니다. 진입 조건 앞에 두어 '지금 추세가 살아 있는가'를 먼저 거르는 용도로 좋습니다.",
        "횡보장에서는 값이 자주 흔들릴 수 있으니 단일 임계값보다 연속 유지나 상위 시간봉 확인을 함께 두면 해석이 쉬워집니다.",
        "강도 지표는 대개 절대 방향을 주지 않으므로 가격 위치나 이동평균과 조합하는 편이 좋습니다.",
      ],
      examples: [
        "추세 필터: adx > 20",
        "강세 구간 유지: supercycle_regime > 0.5",
        "상위 추세 확인: higher_tf_ema < close",
      ],
    },
    volume: {
      meaning: `${indicator.nameKo}은(는) 가격 움직임 뒤에 실제 거래 참여가 붙었는지 확인하는 거래량/수급 계열입니다.`,
      judgment: [
        "가격 돌파가 거래량 확장과 함께 나오면 신호 신뢰도를 높게 보는 경우가 많습니다.",
        "거래량 값 자체는 종목마다 규모 차이가 커서 절대값보다 평균 대비 몇 배인지 보는 쪽이 실전적입니다.",
        "거래량 급증은 종종 마지막 과열 구간에도 나오므로, 캔들 위치와 추세 구조를 함께 봐야 합니다.",
      ],
      examples: [
        "돌파 확인: volume_spike > 0.5 && close > ema20",
        "VWAP 복귀: close > vwap && close[1] <= vwap[1]",
        "참여 약화 경고: volume_ratio < 1.0",
      ],
    },
    volatility: {
      meaning: `${indicator.nameKo}은(는) 가격이 얼마나 넓게 흔들리는지, 또는 현재 구간의 밴드 폭이 얼마나 벌어졌는지를 보여줍니다.`,
      judgment: [
        "변동성 축소는 수렴 준비 구간, 변동성 확장은 추세 전개 구간으로 해석하는 경우가 많습니다.",
        "ATR처럼 가격 단위 지표는 종목 가격대에 따라 절대값 의미가 달라지므로, 퍼센트나 다른 기준선과 함께 해석하는 편이 낫습니다.",
        "밴드 상단/하단은 단순 과열·침체보다 '추세 속 확장'일 수도 있으니 되밀림 여부를 꼭 같이 보세요.",
      ],
      examples: [
        "수렴 감시: range_compression < 0.7",
        "밴드 돌파: close > bollinger_upper",
        "트레일 청산: close < atr_trailing_stop",
      ],
    },
    pattern: {
      meaning: `${indicator.nameKo}은(는) 여러 봉의 고점·저점 배열을 요약해 구조적 패턴을 숫자로 보여주는 패턴 계열입니다.`,
      judgment: [
        "횟수형 패턴은 값이 높을수록 구조가 반복됐다는 뜻입니다. 단일 봉 신호보다 '최근 몇 봉 동안 형태가 누적됐는가'를 볼 때 좋습니다.",
        "패턴 값만으로 바로 진입하기보다, 돌파 가격선이나 거래량 확인을 붙여야 가짜 패턴을 줄일 수 있습니다.",
        "수렴 패턴은 방향을 직접 주지 않는 경우가 많으므로 상단 돌파/하단 이탈 조건을 따로 붙이는 편이 좋습니다.",
      ],
      examples: [
        "삼각 수렴 힌트: lower_high_count >= 3 && higher_low_count >= 3",
        "패턴 뒤 돌파: lower_high_count >= 3 && close > highest_high",
        "패턴 무효화: higher_low_count < 2",
      ],
    },
    misc: {
      meaning: `${indicator.nameKo}은(는) 전략 빌더에서 자주 쓰는 기준선·시간 규칙·복합 프리미티브 계열입니다.`,
      judgment: [
        "이 그룹은 방향을 직접 예측한다기보다 '언제 진입을 허용할지', '어디를 기준선으로 삼을지'를 정하는 조립 부품 역할이 큽니다.",
        "고정 임계값보다 가격/상태/다른 지표와 조합해 진짜 트리거로 만드는 경우가 많습니다.",
        "특히 시간 규칙, 시초 범위, 적응형 청산 계열은 전략 전체 운영 방식에 영향을 줍니다.",
      ],
      examples: [
        "시간 게이트: time_window_guard_allow_entry > 0.5",
        "시초 돌파: close > opening_range_high",
        "기준선 청산: close < high_pullback_level",
      ],
    },
    candlestick: {
      meaning: `${indicator.nameKo}은(는) 한두 봉 이상의 캔들 모양을 신호로 바꾼 패턴입니다.`,
      judgment: [
        "캔들 패턴은 맥락이 핵심입니다. 상승 중 나온 하락 반전형인지, 하락 말미에 나온 상승 반전형인지 먼저 봐야 합니다.",
        "단독 진입보다 지지/저항, 거래량, 다음 봉 확인을 붙여야 실전 체감이 좋아집니다.",
        "특히 단봉 패턴은 노이즈가 많으니 추세 전환 '가능성'으로 읽고 확인 신호를 기다리는 편이 좋습니다.",
      ],
      examples: [
        "반전 후보: hammer_detected && close > ema20",
        "확인 매수: morning_star_detected && close > high[1]",
        "과열 경계: shooting_star_detected && volume_spike > 0.5",
      ],
    },
  };

  return byCategory[indicator.category];
}

function specificGuide(indicator: IndicatorDefinition): IndicatorGuide | undefined {
  const guides: Record<string, IndicatorGuide> = {
    price_source: {
      meaning: "캔들 소스는 계산을 새로 만드는 지표가 아니라, 선택한 종목/지수와 시간봉의 원본 가격 필드를 그대로 꺼내오는 입력 노드입니다.",
      judgment: [
        "상위 필터를 만들 때 가장 단순하고 설명력 좋습니다. 예를 들어 코스피 일봉 종가, 나스닥 1시간 고가 같은 값을 바로 참조할 수 있습니다.",
        "다른 계산이 들어가지 않으므로 '조건 기준값'으로 쓰기에 좋고, 여러 전략이 같은 소스를 공유해도 의미가 흔들리지 않습니다.",
        "출력값은 close/open/high/low/volume/change 중 무엇을 쓸지 꼭 명확히 고르는 편이 좋습니다.",
      ],
      examples: [
        "코스피 일봉 추세 필터: KOSPI 1d close > KOSPI 1d ema20",
        "종목 20분봉 돌파 확인: self 20m high / close 비교",
        "미국 지수 위험회피: NDX 1d change < 0",
      ],
      outputNotes: {
        close: "가장 자주 쓰는 기준값입니다. 종가 기반 추세 필터, 돌파 확정 조건에 적합합니다.",
        open: "갭 비교나 시가 대비 강약 판단에 적합합니다.",
        high: "돌파선, 직전 고점, 시초 범위 상단 비교에 적합합니다.",
        low: "지지 이탈, 손절 기준, 되돌림 깊이 계산에 적합합니다.",
        volume: "거래량 자체를 다른 기준선과 비교할 때 씁니다.",
        change: "현재 봉의 `close - open`입니다. 봉 내부 추진력 확인에 씁니다.",
      },
    },
    rsi: {
      meaning: "RSI는 최근 상승폭과 하락폭의 균형을 0~100으로 압축해 보여주는 대표적인 과열/침체 지표입니다.",
      judgment: [
        "보통 70 이상은 과열, 30 이하는 과매도로 많이 보지만, 강한 추세장에서는 80 이상이나 20 이하도 오래 유지될 수 있습니다.",
        "절대값만 보기보다 30 아래에서 다시 올라오는지, 50을 되찾는지, 직전 고점/저점 대비 다이버전스가 생기는지 같이 보는 편이 좋습니다.",
        "추세장에서는 '과매도 반등'보다 '50 위 유지' 같은 강세 레짐 해석이 더 실용적인 경우가 많습니다.",
      ],
      examples: [
        "눌림 매수: rsi < 35 && close > ema20",
        "회복 확인: rsi > 50 && rsi[1] <= 50",
        "과열 청산 보조: rsi > 75 && close < ema5",
      ],
    },
    stochastic: {
      meaning: "스토캐스틱은 현재 종가가 최근 범위의 어디쯤에 있는지를 빠르게 보여줘 단기 꺾임과 재가속을 보기 좋습니다.",
      judgment: [
        "%K가 빠른 선, %D가 느린 선이라 `%K`의 교차가 먼저 나오고 `%D`가 확인선 역할을 합니다.",
        "80 이상 과열, 20 이하 과매도로 보는 경우가 많지만, 추세장에서는 교차 방향과 위치를 같이 봐야 합니다.",
        "반등 초입을 빨리 잡기 좋지만 노이즈도 많아서 이동평균 지지나 시초 범위 돌파와 함께 쓰면 안정적입니다.",
      ],
      examples: [
        "반등 전환: stoch_k > stoch_d && stoch_k[1] <= stoch_d[1]",
        "과열 이탈: stoch_k < stoch_d && stoch_k > 80",
        "지지 위 재가속: close > ema20 && stoch_k > 20",
      ],
      outputNotes: {
        k: "가장 먼저 움직이는 빠른 선입니다. 초기 전환 감시에 적합합니다.",
        d: "평활된 느린 확인선입니다. `%K` 교차의 기준선으로 씁니다.",
      },
    },
    macd: {
      meaning: "MACD는 빠른 EMA와 느린 EMA의 차이를 이용해 추세와 모멘텀의 방향 변화를 동시에 보여줍니다.",
      judgment: [
        "MACD 본선이 0 위면 중기적으로 상승 쪽 힘이 우세, 0 아래면 하락 쪽 힘이 우세로 읽는 경우가 많습니다.",
        "본선과 시그널선 교차는 전환 신호, 히스토그램 확대/축소는 가속/감속 신호로 해석하면 편합니다.",
        "횡보장에서는 교차가 잦으므로 가격 위치나 추세 필터를 함께 두는 편이 좋습니다.",
      ],
      examples: [
        "상승 재개: macd > macd_signal && macd[1] <= macd_signal[1]",
        "강도 확대: macd_histogram > macd_histogram[1]",
        "0선 위 재가속: macd > 0 && close > ema20",
      ],
    },
    adx: {
      meaning: "ADX는 상승/하락 방향과 별개로 '지금 시장에 추세 힘이 있느냐'를 숫자로 보여주는 강도 필터입니다.",
      judgment: [
        "일반적으로 20 이하 약한 추세, 20~25 이상 추세 형성, 30 이상 강한 추세로 해석하는 경우가 많습니다.",
        "ADX 자체는 방향을 주지 않으므로 `+DI`와 `-DI`, 혹은 가격이 평균선 위/아래인지와 함께 봐야 합니다.",
        "추세 추종 전략에서는 진입 조건 앞에 ADX 필터를 두면 횡보장 진입을 줄이는 데 도움이 됩니다.",
      ],
      examples: [
        "추세 필터: adx > 22",
        "상승 힘 우세: plus_di > minus_di && adx > 20",
        "횡보 회피: adx < 18 이면 신규 진입 금지",
      ],
    },
    bollinger: {
      meaning: "볼린저 밴드는 평균선과 표준편차 폭을 함께 보여줘 현재 가격이 평균에서 얼마나 멀어졌는지 판단하게 해줍니다.",
      judgment: [
        "중심선은 추세 기준, 상단/하단은 확장 경계선으로 보는 경우가 많습니다.",
        "밴드가 좁아지면 수렴, 넓어지면 확산으로 읽기 쉽습니다.",
        "상단 터치만으로 무조건 과열은 아닙니다. 강한 추세장에서는 상단을 타고 가는 경우가 많아 거래량/추세와 함께 봐야 합니다.",
      ],
      examples: [
        "중심선 지지: close > bollinger_middle",
        "상단 돌파: close > bollinger_upper && volume_spike > 0.5",
        "하단 이탈 반등 감시: close < bollinger_lower && rsi < 30",
      ],
    },
    atr: {
      meaning: "ATR은 방향이 아니라 평균 흔들림 폭을 보여주는 변동성 기준선입니다.",
      judgment: [
        "ATR 값이 커지면 손절/트레일 폭을 더 넓혀야 하고, 작아지면 더 촘촘하게 잡을 수 있습니다.",
        "가격 단위 그대로라 종목 가격대에 따라 절대값 의미가 달라집니다. 퍼센트 지표나 장기 ATR과 비율로 비교하는 편이 좋습니다.",
        "진입 신호보다는 손절, 포지션 크기, 트레일링 기준으로 훨씬 자주 쓰입니다.",
      ],
      examples: [
        "변동성 필터: atr > atr[1]",
        "추세 구간만 진입: natr > 2",
        "손절 폭 조정 참고: atr * 2 만큼 여유",
      ],
    },
    atr_trailing_stop: {
      meaning: "ATR 트레일링 스탑은 최근 고점과 평균 변동폭을 같이 써서 '너무 일찍 잘리지 않으면서도 구조적 청산선'을 만들기 위한 지표입니다.",
      judgment: [
        "멀티플라이어가 클수록 청산선이 멀어져 오래 버티고, 작을수록 민감하게 정리합니다.",
        "lookback이 길수록 더 넓은 추세를 따라가고, 짧을수록 최근 고점 기준으로 민감해집니다.",
        "급등주 추세 추종이나 ORB 이후 트레일링 청산에 특히 설명력이 좋습니다.",
      ],
      examples: [
        "트레일 청산: close < atr_trailing_stop",
        "보유 유지: close > atr_trailing_stop && adx > 20",
        "상위 추세 확인 후 관리: close > higher_tf_ema && close < atr_trailing_stop 이면 정리",
      ],
    },
    volume_spike: {
      meaning: "거래량 스파이크는 현재 봉 거래량이 직전 평균 대비 몇 배인지 보고 '이 움직임에 실제 참여가 붙었는가'를 빠르게 판정합니다.",
      judgment: [
        "출력은 bool-like 값으로 쓰는 경우가 많아서 보통 `> 0.5`를 통과 조건으로 둡니다.",
        "threshold가 2면 '평균의 2배 이상'입니다. 낮추면 신호는 많아지고, 높이면 정말 강한 봉만 남습니다.",
        "돌파 확인엔 좋지만 장후반 피크 거래량에도 잘 반응하므로 위치·추세와 함께 봐야 합니다.",
      ],
      examples: [
        "돌파 확인: volume_spike > 0.5 && close > opening_range_high",
        "가짜 돌파 회피: close > ema20 이더라도 volume_spike <= 0.5면 보류",
        "과열 경계: volume_spike > 0.5 && rsi > 80",
      ],
    },
    volume_ratio: {
      meaning: "거래량 비율은 현재 봉이 평균 대비 몇 배인지 숫자 그대로 보여줘, 단순 통과/실패보다 강도 차이를 구분하게 해줍니다.",
      judgment: [
        "1.0은 평균 수준, 2.0은 평균의 2배로 읽으면 편합니다.",
        "volume_spike보다 세밀한 우선순위 정렬이나 점수화에 적합합니다.",
        "장 초반에는 기본적으로 거래량이 커서, 시간대 필터와 같이 쓰는 편이 좋습니다.",
      ],
      examples: [
        "강한 종목 우선 정렬: volume_ratio > 2.5",
        "돌파 확인: close > ema20 && volume_ratio > 1.8",
        "참여 약화 감시: volume_ratio < 1.0",
      ],
    },
    vwap: {
      meaning: "VWAP은 거래량 가중 평균가라서 당일 평균 체결 단가 중심을 보여줍니다. intraday에서 기관 평균 단가 근처 의미로 많이 봅니다.",
      judgment: [
        "가격이 VWAP 위에 있으면 당일 매수 우위, 아래에 있으면 매도 우위로 읽는 경우가 많습니다.",
        "VWAP 재돌파는 눌림 회복 신호, VWAP 이탈은 intraday 약화 신호로 자주 씁니다.",
        "장 초반에는 아직 데이터가 적어 민감하므로 opening range나 거래량 필터를 함께 두면 좋습니다.",
      ],
      examples: [
        "VWAP 회복: close > vwap && close[1] <= vwap[1]",
        "VWAP 위 박스 돌파: close > vwap && range_compression < 0.7",
        "VWAP 이탈 청산: close < vwap",
      ],
    },
    ema_distance_pct: {
      meaning: "EMA 이격률은 종가가 기준 EMA에서 몇 퍼센트 떨어져 있는지 보여줘, 평균에서 얼마나 멀리 도망갔는지 읽기 좋습니다.",
      judgment: [
        "0 근처면 평균 근처, 양수면 평균 위, 음수면 평균 아래입니다.",
        "절대값이 너무 커지면 과열이나 과도한 이탈로 보고, 다시 줄어드는지 보는 식으로 많이 씁니다.",
        "종목마다 가격대가 달라도 퍼센트라 비교가 쉬워 수렴/확산 조건에 적합합니다.",
      ],
      examples: [
        "평균 복귀 후보: ema_distance_pct < -3",
        "과열 경계: ema_distance_pct > 6",
        "확산 확인: ema_distance_pct > ema_distance_pct[1]",
      ],
    },
    range_compression: {
      meaning: "박스 수렴도는 최근 짧은 박스 폭이 직전 더 긴 박스 폭보다 얼마나 줄었는지 보여줘, 조용히 에너지가 모이는 구간을 찾기 좋습니다.",
      judgment: [
        "값이 낮을수록 최근 박스가 더 조여졌다는 뜻입니다.",
        "0.6~0.8 이하 같은 기준으로 수렴을 잡고, 이후 거래량과 돌파를 기다리는 구조가 자주 쓰입니다.",
        "수렴만으로 방향을 알 수는 없으니 상단 돌파/하단 이탈 조건을 따로 붙여야 합니다.",
      ],
      examples: [
        "수렴 감시: range_compression < 0.7",
        "수렴 후 돌파: range_compression < 0.7 && close > highest_high",
        "실패 정리: range_compression 커지는데 close가 vwap 아래면 보류",
      ],
    },
    opening_range: {
      meaning: "시초 범위는 장 시작 후 첫 N봉의 상단/하단/중간값을 잡아 ORB 계열 전략의 기준선을 만들어줍니다.",
      judgment: [
        "opening_bars가 1이면 첫 봉, 2면 첫 두 봉을 합친 범위를 기준으로 봅니다.",
        "상단 돌파는 장초 강세 지속, 하단 이탈은 시초 약세 지속으로 해석하는 경우가 많습니다.",
        "장초 변동이 큰 종목일수록 거래량 확인이나 상위 추세 필터를 함께 두는 편이 좋습니다.",
      ],
      examples: [
        "ORB 진입: close > opening_range_high && volume_spike > 0.5",
        "중간값 이탈 청산: close < opening_range_mid",
        "하단 붕괴 회피: close < opening_range_low 이면 신규 진입 금지",
      ],
    },
    time_window_guard: {
      meaning: "시간 규칙 가드는 intraday 전략에서 '언제 신규 진입하고 언제 강제 청산할지'를 지표처럼 연결하게 해주는 운영 프리미티브입니다.",
      judgment: [
        "신호가 좋아 보여도 전략이 허용한 시간 밖이면 진입하지 않게 만드는 운영 안전장치입니다.",
        "장마감 강제 정리 여부와 오버나잇 허용 여부를 전략 안에서 명시적으로 보이게 해줍니다.",
        "거의 항상 진입/청산 조건 앞의 게이트로 놓는 편이 좋습니다.",
      ],
      examples: [
        "진입 허용: time_window_guard_allow_entry > 0.5",
        "마감 정리: time_window_guard_force_exit > 0.5",
        "당일청산형 전략: overnight_allowed <= 0.5",
      ],
    },
    disparity: {
      meaning: "이격도는 현재가를 이동평균 대비 100 기준으로 표시해 평균에서 얼마나 떨어졌는지 직관적으로 읽기 좋습니다.",
      judgment: [
        "100이면 평균과 같은 위치, 103이면 평균보다 3% 위, 97이면 평균보다 3% 아래로 보면 됩니다.",
        "100 근처로 눌리면 수렴, 크게 벌어지면 확산으로 읽기 쉬워 수렴돌파 전략에 잘 맞습니다.",
        "너무 높은 값은 추격 리스크, 너무 낮은 값은 반등 후보이지만 추세 반전 확인이 함께 필요합니다.",
      ],
      examples: [
        "수렴: disparity > 98 && disparity < 102",
        "상방 확산: disparity > 103",
        "평균 복귀 후보: disparity < 96 && rsi < 30",
      ],
    },
    high_pullback_level: {
      meaning: "최근 고점 하락 트리거는 최근 최고가에서 정한 퍼센트만큼 되돌리면 닿는 가격선을 바로 계산해 줍니다.",
      judgment: [
        "급등 뒤 눌림폭 청산 기준을 설명하기 좋습니다.",
        "고점 추적을 직접 상태로 쓰지 않고도 '최고가 대비 몇 % 빠지면 정리'를 간단히 만들 수 있습니다.",
        "너무 짧은 lookback은 최근 작은 고점에 자꾸 반응할 수 있으니 전략 길이에 맞춰야 합니다.",
      ],
      examples: [
        "트레일 청산: close <= high_pullback_level",
        "강한 추세만 유지: close > ema20 && close > high_pullback_level",
        "부분청산 트리거: close <= high_pullback_level 이면 scale_out",
      ],
    },
    high_breakout_level: {
      meaning:
        "고가 돌파 진입선은 직전 N봉 최고가(현재봉 제외)에서 정한 퍼센트만큼 더 오른 가격선을 바로 계산해 줍니다. 식은 '직전 N봉 최고가 × (1 + breakout_pct/100)'이고, 종가가 이 선을 넘으면 고가를 breakout_pct%만큼 돌파한 급등 진입 신호입니다.",
      judgment: [
        "분봉 급등(고가 돌파) 진입 기준을 조건 한 줄로 만들 때 좋습니다 — 우변에 산술식을 못 쓰는 스테이지 빌더에서 'close >= 진입선' 한 줄로 끝납니다.",
        "offset_bars=1로 현재봉을 빼야 자기 자신을 돌파로 오인하지 않습니다.",
        "breakout_pct가 너무 작으면 잔잔한 신고가에도 진입하고, 너무 크면 진입이 늦습니다(보통 0.5~3%).",
      ],
      examples: [
        "고가 돌파 매수: close >= high_breakout_level",
        "거래량 동반 돌파만: close >= high_breakout_level && volume > vol_avg * 1.5",
        "추세 위 돌파만: close >= high_breakout_level && close > ema20",
      ],
    },
    low_rebound_level: {
      meaning: "최근 저점 상승 트리거는 최근 최저가에서 정한 퍼센트만큼 반등했을 때의 가격선을 계산해 재진입 기준선으로 쓰기 좋습니다.",
      judgment: [
        "무턱대고 바닥 잡기보다, 최소한 '저점에서 얼마는 올라와야 한다'는 확인 절차를 만들 때 좋습니다.",
        "특히 손절 뒤 재진입 전략에서 설명력이 높습니다.",
        "너무 작은 반등 퍼센트는 가짜 반등을 많이 잡을 수 있습니다.",
      ],
      examples: [
        "재진입 확인: close >= low_rebound_level",
        "저점 회복 뒤 매수: close >= low_rebound_level && close > ema20",
        "반등 실패 보류: close < low_rebound_level",
      ],
    },
    recent_extrema_band: {
      meaning: "최근 고저점 기준 밴드는 최근 최고/최저를 동시에 잡고, 양쪽 트리거를 함께 만들어 고점·저점 기반 전략을 한 노드로 묶기 좋습니다.",
      judgment: [
        "리스크 선, 재진입 선, 박스 상단/하단 같은 기준을 한 번에 만들 수 있습니다.",
        "absolute/ratio 설정에 따라 반대편 트리거 의미가 달라지니 무엇을 기준으로 쓸지 먼저 정해야 합니다.",
        "설정은 많지만 구조적으로 기준선을 통일할 수 있어 전략 설명이 좋아집니다.",
      ],
      examples: [
        "박스 돌파: close > high_ref",
        "되돌림 청산: close < high_trigger",
        "저점 회복 재진입: close > low_trigger",
      ],
    },
    supercycle_regime: {
      meaning: "슈퍼사이클 레짐은 RSI 레짐, EMA 기울기, ATR 확장, 거래량 확장을 합쳐 '지금이 강한 추세 전개 구간인가'를 단일 플래그와 점수로 보여줍니다.",
      judgment: [
        "단일 지표보다 보수적인 진입 필터로 쓰기 좋습니다.",
        "active는 빠른 게이트, score는 얼마나 강하게 통과했는지 구분하는 용도로 좋습니다.",
        "trend-following 전략에 특히 잘 맞고, mean reversion 전략에는 너무 늦을 수 있습니다.",
      ],
      examples: [
        "강한 장만 진입: supercycle_regime_active > 0.5",
        "우선순위 정렬: supercycle_regime_score >= 3",
        "ORB 강화 필터: close > opening_range_high && supercycle_regime_active > 0.5",
      ],
    },
    adaptive_exit: {
      meaning: "적응형 청산은 강한 추세장에서는 청산을 늦추고, 약한 구간에서는 더 민감하게 정리하도록 트레일 비율과 청산 허용 여부를 조정합니다.",
      judgment: [
        "강한 종목을 너무 빨리 잘라버리는 문제를 줄이기 위한 청산용 프리미티브입니다.",
        "trail_level만 쓰는 것보다 allow_exit, inhibit_exit, bull_mode를 함께 보면 왜 아직 버티는지 설명이 쉬워집니다.",
        "급등주 추세 추종, ORB 이후 런너 관리, 슈퍼사이클 전략과 궁합이 좋습니다.",
      ],
      examples: [
        "적응형 청산: close < adaptive_exit_trail_level && adaptive_exit_allow_exit > 0.5",
        "강세 보호: adaptive_exit_inhibit_exit > 0.5 이면 일반 청산 보류",
        "과열 정리: adaptive_exit_overheat_exit > 0.5 && rsi > 80",
      ],
    },
    rsi_regime: {
      meaning: "RSI 레짐은 최근 N봉 동안 RSI가 강세 기준선 위를 유지했는지, 약세 상한 아래에 눌렸는지를 봐서 국면을 단순화합니다.",
      judgment: [
        "단일 RSI 값보다 '최근 구간이 계속 강했는가'를 보고 싶을 때 유용합니다.",
        "bull 출력은 추세 추종 진입 필터, bear 출력은 회피/숏 필터로 쓰기 좋습니다.",
        "lookback을 너무 짧게 주면 순간 노이즈에 민감해질 수 있습니다.",
      ],
      examples: [
        "강세장만 매수: rsi_regime_bull > 0.5",
        "약세장 회피: rsi_regime_bear <= 0.5",
        "상위 추세 필터와 결합: close > ema20 && rsi_regime_bull > 0.5",
      ],
    },
    higher_tf_ema: {
      meaning: "상위 봉 EMA는 현재 실행 봉보다 큰 묶음 봉 기준 평균선을 계산해, 하위 봉 전략에서 상위 추세를 직접 읽게 해줍니다.",
      judgment: [
        "하위 봉 신호가 많을 때 상위 추세 방향과 같은 것만 남기는 필터로 매우 좋습니다.",
        "group_bars는 현재 봉 몇 개를 묶어 상위 봉 하나로 볼지 뜻합니다.",
        "짧은 분봉 추격 전략의 과매수 진입을 줄이는 데 도움이 됩니다.",
      ],
      examples: [
        "상위 추세 필터: close > higher_tf_ema",
        "눌림목만 허용: low <= higher_tf_ema && close > higher_tf_ema",
        "상위 추세 꺾임 회피: close < higher_tf_ema 이면 신규 진입 금지",
      ],
    },
    higher_tf_rsi_regime: {
      meaning: "상위 봉 RSI 레짐은 상위 시간축의 강세/약세 국면을 하위 봉 전략 안으로 가져오는 필터입니다.",
      judgment: [
        "분봉 신호가 좋아 보여도 상위 봉 국면이 약세면 보류하는 식의 보수적 운영에 좋습니다.",
        "higher_tf_ema와 함께 쓰면 방향과 강도를 동시에 필터링할 수 있습니다.",
        "lookback과 group_bars가 길수록 훨씬 느리게 바뀌는 대신 노이즈가 줄어듭니다.",
      ],
      examples: [
        "상위 강세에서만 진입: higher_tf_rsi_regime_bull > 0.5",
        "상위 약세 회피: higher_tf_rsi_regime_bear <= 0.5",
        "복합 필터: close > higher_tf_ema && higher_tf_rsi_regime_bull > 0.5",
      ],
    },
    macd_divergence: {
      meaning: "MACD 다이버전스는 가격 피벗과 MACD 피벗이 서로 다른 방향을 가는 구간을 잡아 반전 가능성을 찾습니다.",
      judgment: [
        "강세 다이버전스는 가격 저점은 더 낮아졌는데 MACD 저점은 높아지는 경우를, 약세 다이버전스는 그 반대를 뜻합니다.",
        "다이버전스만으로 바로 진입하기보다 EMA 재돌파, 시초 범위 회복 같은 가격 확인을 붙이는 편이 좋습니다.",
        "pivot_span이 커질수록 더 큰 구조만 잡고, 작을수록 잦은 작은 반전에 민감해집니다.",
      ],
      examples: [
        "반전 후보: macd_divergence_bull > 0.5",
        "가격 확인 후 진입: macd_divergence_bull > 0.5 && close > ema20",
        "약세 경고: macd_divergence_bear > 0.5",
      ],
    },
    rsi_divergence: {
      meaning: "RSI 다이버전스는 가격 피벗과 RSI 피벗의 방향 차이를 이용해 반전 후보를 찾습니다.",
      judgment: [
        "가격은 더 낮은 저점인데 RSI는 더 높은 저점이면 약세 에너지가 약해지는 신호로 해석합니다.",
        "MACD 다이버전스보다 조금 더 빠르게 잡히는 대신 가짜 신호도 많을 수 있습니다.",
        "추세 필터와 가격 회복 조건을 함께 두는 것이 실전 체감이 좋습니다.",
      ],
      examples: [
        "강세 반전 후보: rsi_divergence_bull > 0.5",
        "확인 진입: rsi_divergence_bull > 0.5 && close > ema20",
        "약세 경고: rsi_divergence_bear > 0.5",
      ],
    },
    stochastic_divergence: {
      meaning: "스토캐스틱 다이버전스는 가격 피벗과 스토캐스틱 %D 피벗의 방향 차이를 잡아 단기 반전 가능성을 빠르게 보여줍니다.",
      judgment: [
        "세 지표 다이버전스 중에서도 민감한 편이라 초기 반등 포착엔 좋지만 확인 조건이 더 중요합니다.",
        "짧은 분봉 전략, 눌림 반등 전략, 장초 반전 전략에 잘 맞습니다.",
        "너무 잦게 나오면 pivot_span을 키우거나 상위 추세 필터를 추가하는 편이 좋습니다.",
      ],
      examples: [
        "단기 반등 후보: stochastic_divergence_bull > 0.5",
        "과열 약세 경고: stochastic_divergence_bear > 0.5",
        "재돌파 확인: stochastic_divergence_bull > 0.5 && close > ema20",
      ],
    },
    pivot: {
      meaning: "피벗 포인트는 좌우 봉 비교를 통해 '여기가 최근 구조적 고점/저점인가'를 추출하는 기준점입니다.",
      judgment: [
        "left/right를 크게 주면 더 큰 구조만 잡고, 작게 주면 작은 파동까지 많이 잡습니다.",
        "다이버전스, 삼각수렴, 지지/저항 구획을 만들 때 기본 부품처럼 쓰입니다.",
        "단독 진입보다 최근 고점/저점 위치를 시각화하고 다른 조건과 연결하는 데 더 유용합니다.",
      ],
      examples: [
        "저점 반등 확인: pivot_low != null && close > ema20",
        "고점 돌파 확인: close > pivot_high",
        "구조 약화: 새로운 pivot_low가 이전보다 낮아짐",
      ],
    },
  };
  return guides[indicator.id];
}

export function getIndicatorGuide(indicator: IndicatorDefinition): IndicatorGuide {
  return specificGuide(indicator) ?? categoryGuide(indicator);
}

export function getIndicatorOutputNote(indicator: IndicatorDefinition, outputId?: string): string | undefined {
  if (!outputId) {
    return undefined;
  }
  const guide = getIndicatorGuide(indicator);
  return guide.outputNotes?.[outputId] ?? OUTPUT_NOTE_FALLBACKS[outputId];
}
