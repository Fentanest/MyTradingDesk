/** 오류 원문은 거래 화면에 노출하지 않고 데이터 부재의 이유만 안내한다. */
export function indexDataNotice(reason: string | undefined, intraday: boolean): string {
  const period = intraday ? "당일 데이터" : "지수 차트";
  if (reason && /calendar|장\s*달력|장운영\s*캘린더/i.test(reason)) {
    return `장운영 캘린더를 확인할 수 없어 ${period}를 불러오지 못했습니다.`;
  }
  if (reason && /시세 캐시 미확보: (gap|provider_not_provided|missing)\b/.test(reason)) {
    return `${period}의 일부 구간을 확보하지 못해 차트를 표시할 수 없습니다.`;
  }
  if (reason) return `${period}를 불러오지 못했습니다. 잠시 후 다시 시도해 주세요.`;
  return intraday
    ? "당일 데이터가 없습니다. 당일 전체 구간을 확인하지 못했습니다."
    : "저장 데이터가 없습니다.";
}
