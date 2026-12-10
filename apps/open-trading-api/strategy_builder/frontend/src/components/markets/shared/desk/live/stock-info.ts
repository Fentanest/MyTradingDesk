/**
 * 기업정보 라이브 매핑 — context-service 3패널 + 재무 재사용 → `DeskStockInfo`.
 *
 * **국장/미장 공용 1개** 매퍼다(`live/financials.ts` 선례). 화면의
 * `DeskStockInfoPanel` 이 요구하는 네 조각을 각각 다른 소스에서 채운다:
 *
 *   facts      ← `company-overview` 패널 (KR: OpenDART 회사개요 + KRX 상장정보,
 *                US: Yahoo Finance company overview)
 *   financials ← `financials` 패널 — **재무 도메인이 이미 받는 응답을 재사용**한다.
 *                `live/context-panel.ts` 의 프라미스 캐시가 두 도메인의 호출을
 *                하나로 합치므로 HTTP 는 늘지 않는다(CLAUDE.md 규칙 7).
 *   filings    ← `official` 패널 (KR: OpenDART, US: SEC)
 *   reports    ← `reports` 패널 (KR: 네이버 증권사 리포트 PDF + 씽크풀 리포트
 *                브리핑, US: 브로커 등급 변경)
 *
 * ── 지연 대응 ───────────────────────────────────────────────────────────
 * 이 세 패널은 콜드 빌드가 6~17초라 재무·뉴스와 같은 주기로 돌리면 안 된다
 * (실측 2026-08-04: `company-overview?force_refresh=true` = **16.5초**. 캐시가
 * 살아 있으면 같은 요청이 0.018초다 — 즉 늦는 건 캐시 미스 회차뿐이다).
 * 그래서 (a) 도메인을 `stockInfo` 로 따로 떼어 폴 주기를 15분으로 잡고,
 * (b) 네 패널을 `Promise.allSettled` 로 **병렬** 조회해 하나가 늦어도 나머지가
 * 막히지 않게 하며, (c) 실패한 조각만 빈 배열로 남기고 사유를 partialNote 에
 * 적는다. 전부 실패했을 때만 도메인 실패로 throw 한다(목업 복귀).
 *
 * ── 지어내지 않는 것들(실측 근거) ───────────────────────────────────────
 *  - **목표주가·괴리율**: 네이버 증권사 리포트 목록 응답에는 목표가가 없고
 *    (`{title, broker, published_at, views, link}` 뿐), 씽크풀 `[리포트 브리핑]`
 *    제목에만 `목표가 3,300,000원 - 현대차증권` 형태로 실린다. 목표가가 없는
 *    행은 `target` 을 **싣지 않고**, 괴리율(`rate`)은 현재가가 있어야 나오는
 *    값이라 이 도메인에서 전 건 생략한다 — 0% 로 메우면 "괴리 없음"이라는
 *    없는 진술이 선다.
 *  - **YoY**: 소스 `growth_annual` 이 값을 안 주고 직전기 값도 없으면 `yoy` 를
 *    생략한다(금액 행 자체는 살린다).
 *  - **미장 공시**: us/NVDA `official` 은 `status:"empty"`, filing_entries 0건이
 *    실제 상태다. 채우지 않고 빈 목록 + 사유로 남긴다.
 *  - **리포트 원문 링크**: 소스가 글 단위 URL 을 안 주는 경우가 있다(실측
 *    2026-08-04: us/NVDA `action_entries[].link` 5건 전부 `""`, kr/000660 씽크풀
 *    엔트리는 12건 전부 같은 `https://www.thinkpool.com/item/000660` 종목 허브).
 *    이때도 목록 페이지로는 보내되 **`hrefIsHub` 를 세워** 화면이 「원문 열기」가
 *    아닌 다른 어휘로 그리게 하고, 몇 건이 그런지 notes 에 적는다 — 커뮤니티
 *    패널이 StockTwits/Reddit permalink 부재를 열 머리 note 로 밝히는 것과 같은
 *    규약이다. 링크가 살아 있다는 이유로 목록 페이지를 원문인 척 내보내면 KIS
 *    헤드라인을 걷어낸 이유와 똑같은 결함이 된다.
 */

import { koreanOnlyText } from "@/lib/api/client";
import type { ContextPanelMeta, ContextPanelResponse } from "@/lib/api/context";
import { getDeskProductInfo, type DeskProductInfo } from "@/lib/api/product-info";
import { formatKrw } from "@/lib/markets/shared/desk-format";
import type { DeskStockInfo } from "../types";
import {
  CONTEXT_PANEL_LABELS,
  formatShortDate,
  keyValueLines,
  loadContextPanel,
  panelEntries,
  panelNotes,
  parsePanelTime,
  type ContextMarket,
} from "./context-panel";
import type { DeskDomainPatch } from "./types";
import { collectFinancialSourceBadges } from "../DeskFinancialSourceBadges";

type HistoryGroup = NonNullable<ContextPanelMeta["statement_history_groups"]>[number];

/* ── 숫자 포맷 ─────────────────────────────────────────────────────────── */

function toNumber(raw: unknown): number | null {
  if (typeof raw === "number") return Number.isFinite(raw) ? raw : null;
  if (typeof raw !== "string") return null;
  const n = Number(raw.replace(/[,\s]/g, ""));
  return Number.isFinite(n) ? n : null;
}

/** 백만원 단위 값 → `97조 1,467억`. 재무 요약 칸이 좁아 조/억 2단으로 접는다. */
function formatKrwFromMillion(value: number): string {
  const won = value * 1e6;
  const sign = won < 0 ? "-" : "";
  const abs = Math.abs(won);
  let jo = Math.floor(abs / 1e12);
  let eok = Math.round((abs % 1e12) / 1e8);
  if (eok >= 10_000) {
    jo += 1;
    eok = 0;
  }
  if (jo > 0) return `${sign}${jo.toLocaleString("ko-KR")}조 ${eok.toLocaleString("ko-KR")}억`;
  if (eok > 0) return `${sign}${eok.toLocaleString("ko-KR")}억`;
  return `${sign}${Math.round(abs / 1e6).toLocaleString("ko-KR")}백만`;
}

/** 백만USD 단위 값 → `$215.9B`. */
function formatUsdFromMillion(value: number): string {
  const sign = value < 0 ? "-" : "";
  const abs = Math.abs(value);
  if (abs >= 1e6) return `${sign}$${(abs / 1e6).toFixed(2)}T`;
  if (abs >= 1e3) return `${sign}$${(abs / 1e3).toFixed(1)}B`;
  return `${sign}$${Math.round(abs).toLocaleString("en-US")}M`;
}

/** 원단위 USD 문자열(`"5013020082176"`) → `$5.01T`. */
function formatUsdRaw(value: number): string {
  return formatUsdFromMillion(value / 1e6);
}

function formatDate8(raw: string): string {
  const m = /^(\d{4})(\d{2})(\d{2})$/.exec(raw.trim());
  return m ? `${m[1]}-${m[2]}-${m[3]}` : raw;
}

/* ── 1) 기업 개요 ──────────────────────────────────────────────────────── */

type FactSpec = {
  label: string;
  /** 소스 키 후보(앞에서부터 먼저 잡히는 것). 대소문자가 소스마다 다르다. */
  keys: string[];
  format?: (raw: string) => string | null;
};

/**
 * 국장 — OpenDART 회사개요(평문 `Key: Value`) + KRX 상장정보(`- Key: Value`).
 * 라벨은 소스가 영문이라 화면용 한글로 바꾼다(값은 손대지 않는다).
 */
const KR_FACTS: FactSpec[] = [
  { label: "종목명", keys: ["Stock Name", "Korean name"] },
  { label: "종목코드", keys: ["Stock Code", "Stock code"] },
  { label: "시장", keys: ["Market"] },
  { label: "대표이사", keys: ["CEO"] },
  { label: "상장일", keys: ["Listing date"], format: formatDate8 },
  {
    label: "상장주식수",
    keys: ["Listed shares"],
    format: (raw) => {
      const n = toNumber(raw);
      return n == null ? raw : `${n.toLocaleString("ko-KR")}주`;
    },
  },
  {
    label: "액면가",
    keys: ["Par value"],
    format: (raw) => {
      const n = toNumber(raw);
      return n == null ? raw : formatKrw(n);
    },
  },
  { label: "증권구분", keys: ["Security type"] },
  { label: "설립일", keys: ["Incorporation Date"], format: formatDate8 },
  {
    label: "결산월",
    keys: ["Fiscal Year End"],
    format: (raw) => (/^\d{1,2}$/.test(raw.trim()) ? `${Number(raw)}월` : raw),
  },
  { label: "업종", keys: ["Industry Name", "Industry", "Industry Code"],
    format: (raw) => /^261\d*$/.test(raw) ? `반도체(${raw})` : /^\d+$/.test(raw) ? `업종 코드 ${raw}` : raw },
  { label: "홈페이지", keys: ["Homepage"] },
];

/** 미장 — Yahoo Finance 평문 `Key: Value`. 스케일이 모호한 비율(배당수익률·마진)은 뺀다. */
const US_FACTS: FactSpec[] = [
  { label: "종목명", keys: ["Name"] },
  { label: "섹터", keys: ["Sector"] },
  { label: "산업", keys: ["Industry"], format: (raw) => ({ Technology: "기술", Healthcare: "헬스케어", Financial: "금융", Industrials: "산업재", Energy: "에너지", "Consumer Cyclical": "경기소비재" }[raw] ?? raw) },
  {
    label: "시가총액",
    keys: ["Market Cap"],
    format: (raw) => {
      const n = toNumber(raw);
      return n == null ? raw : formatUsdRaw(n);
    },
  },
  { label: "PER(TTM)", keys: ["PE Ratio (TTM)"], format: ratio2 },
  { label: "선행 PER", keys: ["Forward PE"], format: ratio2 },
  { label: "PBR", keys: ["Price to Book"], format: ratio2 },
  { label: "EPS(TTM)", keys: ["EPS (TTM)"], format: usd2 },
  { label: "베타", keys: ["Beta"], format: ratio2 },
  { label: "52주 최고", keys: ["52 Week High"], format: usd2 },
  { label: "52주 최저", keys: ["52 Week Low"], format: usd2 },
  { label: "200일 평균", keys: ["200 Day Average"], format: usd2 },
];

function ratio2(raw: string): string {
  const n = toNumber(raw);
  return n == null ? raw : n.toFixed(2);
}

function usd2(raw: string): string {
  const n = toNumber(raw);
  return n == null ? raw : `$${n.toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
}

function buildFacts(panel: ContextPanelResponse, market: ContextMarket): DeskStockInfo["facts"] {
  // 평문 `Key: Value` 는 markdown 본문에 그대로 있다(섹션 불릿 `- Key: Value` 포함).
  const kv = keyValueLines(panel.markdown ?? "");
  const profile = panel.meta?.company_profile ?? panel.company_profile;
  if (profile?.name && !kv.has("Stock Name") && !kv.has("Name")) {
    kv.set(market === "kr" ? "Stock Name" : "Name", profile.name);
  }
  const specs = market === "kr" ? KR_FACTS : US_FACTS;
  const facts: DeskStockInfo["facts"] = [];
  for (const spec of specs) {
    const key = spec.keys.find((k) => (kv.get(k) ?? "").trim().length > 0);
    if (!key) continue;
    const raw = (kv.get(key) ?? "").trim();
    // Finnhub profile2's capitalization is millions of USD; Yahoo's is USD.
    const finnhub = /Finnhub/i.test(kv.get("Source") ?? "");
    const value = market === "us" && spec.label === "시가총액" && finnhub && toNumber(raw) != null
      ? formatUsdFromMillion(toNumber(raw)!) : spec.format ? spec.format(raw) : raw;
    if (value) facts.push({ label: spec.label, value });
  }
  return facts;
}

/* ── 2) 재무 요약(이미 받은 financials 응답 재사용) ────────────────────── */

function groupById(panel: ContextPanelResponse, id: string): HistoryGroup | undefined {
  const groups = panel.meta?.statement_history_groups ?? panel.statement_history_groups ?? [];
  return groups.find((g) => g.id === id);
}

function rowValues(group: HistoryGroup | undefined, label: string): (number | null)[] | null {
  const rows = group?.rows ?? group?.series ?? [];
  return rows.find((r) => r.label === label)?.values ?? null;
}

/** 표시 라벨과 분리한 연간 기간 키. 비12월 결산은 소득 축의 달력 연도에서 역산한다. */
function annualPeriodKey(group: HistoryGroup | undefined, index: number): string {
  if (group?.ratio_basis?.business_year != null) return String(group.ratio_basis.business_year);
  const period = group?.periods[index] ?? "";
  const match = /^(?:사업연도\s+)?(\d{4})(-\d{2}-\d{2})?$/.exec(period);
  if (!match) return period;
  const offset = match[2] ? group?.fiscal_calendar?.year_offset ?? 0 : 0;
  return String(Number(match[1]) - offset);
}

/**
 * 연간 손익 최신기 + 같은 기간 공시에서 공용 함수가 계산한 성장률.
 * 비교 입력이 없으면 YoY만 생략하고 금액 행은 보존한다.
 */
function buildSummaryFinancials(
  panel: ContextPanelResponse,
  market: ContextMarket,
): DeskStockInfo["financials"] {
  const income = groupById(panel, "income_annual");
  const growth = groupById(panel, "disclosure_ratios_annual");
  const legacyGrowth = growth ? undefined : groupById(panel, "growth_annual");
  const periods = income?.periods ?? [];
  const last = periods.length - 1;
  if (last < 0) return [];

  const fmtAmount = market === "kr" ? formatKrwFromMillion : formatUsdFromMillion;
  const out: DeskStockInfo["financials"] = [];

  const currentKey = annualPeriodKey(income, last);
  const amountRow = (label: string, growthLabel: string, legacyLabel: string) => {
    const values = rowValues(income, label);
    const current = values?.[last];
    if (current == null) return;
    let yoy = growth && annualPeriodKey(growth, 0) === currentKey
      ? rowValues(growth, growthLabel)?.[0] ?? null : null;
    if (!growth) {
      const index = legacyGrowth?.periods.findIndex((_, i) => annualPeriodKey(legacyGrowth, i) === currentKey) ?? -1;
      yoy = rowValues(legacyGrowth, legacyLabel)?.[index] ?? null;
      const previous = values?.[last - 1];
      if (yoy == null && previous != null && previous > 0
        && Number(currentKey) - Number(annualPeriodKey(income, last - 1)) === 1) {
        yoy = ((current - previous) / previous) * 100;
      }
    }
    out.push({
      label: `${label} (${periods[last]})`,
      value: fmtAmount(current),
      ...(yoy == null ? {} : { yoy: Number(yoy.toFixed(1)) }),
    });
  };

  amountRow("매출액", "매출액 증가율", "매출 성장률");
  amountRow("영업이익", "영업이익 증가율", "영업이익 성장률");
  amountRow("순이익", "순이익 증가율", "순이익 성장률");

  // 신규 공시 그룹이 없는 기존 캐시의 수익성 행도 보존한다.
  if (!growth) {
    const profitability = groupById(panel, "profitability_annual");
    const index = profitability?.periods.findIndex((_, i) => annualPeriodKey(profitability, i) === currentKey) ?? -1;
    const margins = rowValues(profitability, "영업이익률");
    const current = margins?.[index];
    const previous = margins?.[index - 1];
    if (current != null) out.push({ label: `영업이익률 (${periods[last]})`, value: `${current.toFixed(1)}%`,
      ...(previous == null ? {} : { yoy: Number((current - previous).toFixed(1)) }) });
  }

  return out;
}

const DISCLOSURE_RATIO_LABELS = ["ROE", "ROA", "부채비율", "유동비율", "당좌비율", "유보비율", "영업이익률", "순이익률", "매출총이익률", "매출액 증가율", "영업이익 증가율", "순이익 증가율", "자기자본 증가율", "총자산 증가율"];

function disclosureRatioRows(panel: ContextPanelResponse | null): DeskStockInfo["financials"] {
  const group = panel ? groupById(panel, "disclosure_ratios_annual") : undefined;
  const rows = group?.rows ?? group?.series ?? [];
  return DISCLOSURE_RATIO_LABELS.map(label => {
    const row = rows.find(item => item.label === label);
    const value = row?.values[0];
    return {
      label,
      value: value != null && Number.isFinite(value) ? `${value.toFixed(2)}%` : "-",
      detail: row?.formula ? `${row.formula} · 분모: ${row.denominator}` : "공시 입력 또는 비교 기준 없음",
    };
  });
}

/** 요약 재무가 실제로 쓰는 연간 그룹의 출처 배지. */
function summaryFinancialSourceBadges(panel: ContextPanelResponse | null): string[] {
  if (!panel) return [];
  const ids = ["income_annual"];
  if (groupById(panel, "disclosure_ratios_annual")) ids.push("disclosure_ratios_annual");
  else ids.push("growth_annual", "profitability_annual");
  const groups = ids
    .map((id) => groupById(panel, id))
    .filter((group): group is HistoryGroup => group != null);
  return collectFinancialSourceBadges(groups);
}

function disclosureRatioBasis(panel: ContextPanelResponse | null): string {
  const basis = panel ? groupById(panel, "disclosure_ratios_annual")?.ratio_basis : undefined;
  if (!basis) return `공시 재무비율 · ${!panel || panel.status === "failed" ? "조회 실패" : "기준 자료 없음"} · -는 계산 불가`;
  const period = basis.period_start && basis.period_end ? `연간 ${basis.period_start} ~ ${basis.period_end}`
    : basis.period_end ? `${basis.period_end.slice(0, 4)}년 ${basis.period_end.slice(5, 7)}월 결산 · 사업연도 ${basis.business_year}`
    : `사업연도 ${basis.business_year ?? "미확인"}`;
  return `${period} · ${basis.report_kind} · ${basis.source} · ${basis.currency} · ${basis.basis} · ${basis.accounting} · ROE·ROA 기말 분모 · 증가율 전년 동기 대비 · -는 계산 불가`;
}

/* ── 3) 공시 ───────────────────────────────────────────────────────────── */

const FILING_TITLE_SUFFIX = /\s*\(company:\s*([^,]*),\s*date:\s*(\d{8})\s*,\s*filer:\s*([^)]*)\)\s*$/;

function registryLabel(link: string, fallback: string | undefined): string {
  const host = (() => {
    try {
      return new URL(link).hostname;
    } catch {
      return "";
    }
  })();
  if (/dart\.fss\.or\.kr$/i.test(host)) return "DART";
  if (/(^|\.)sec\.gov$/i.test(host)) return "SEC";
  return (fallback ?? "").trim() || host || "—";
}

function buildFilings(panel: ContextPanelResponse): DeskStockInfo["filings"] {
  const entries = panelEntries(panel, "filing_entries");
  const rows = entries
    .map((entry) => {
      // 0~2번 항목은 form/filed_at/receipt_no 가 전부 빈 문자열이고 회사·날짜·
      // 제출인이 title 문자열 안에 박혀 있다(실측). 접미를 떼어 제목을 살린다.
      const rawTitle = (entry.title ?? "").trim();
      const suffix = FILING_TITLE_SUFFIX.exec(rawTitle);
      const title = (suffix ? rawTitle.slice(0, suffix.index) : rawTitle).trim();
      // 정기보고서는 form("분기보고서 (2026.03)")이 제목보다 읽기 쉽다.
      const label = (entry.form ?? "").trim() || title || rawTitle;
      if (!label) return null;

      // SEC 본문 응답은 원문 주소를 link 대신 source에 싣기도 한다.
      const source = (entry.source ?? "").trim();
      const link = (entry.link ?? "").trim() || (/^https?:\/\//i.test(source) ? source : "");
      const filedAt = (entry.filed_at ?? "").trim();
      const receiptDate = (entry.receipt_date ?? "").trim();
      const stamp = filedAt || (receiptDate && formatDate8(receiptDate)) || (suffix ? formatDate8(suffix[2]) : "");
      const ms = parsePanelTime(stamp);

      return {
        sortAt: ms ?? 0,
        date: ms == null ? stamp : formatShortDate(ms),
        title: label,
        source: registryLabel(link, entry.source),
        // 원문 URL 이 없는 건은 `href` 를 싣지 않는다 — 빈 링크를 그리지 않는다.
        ...(link ? { href: link } : {}),
      };
    })
    .filter((row): row is NonNullable<typeof row> => row != null)
    .sort((a, b) => b.sortAt - a.sortAt)
    .slice(0, 12);
  return rows.map((row) => {
    const out: DeskStockInfo["filings"][number] & { sortAt?: number } = { ...row };
    delete out.sortAt;
    return out;
  });
}

/* ── 4) 증권사 리포트 ──────────────────────────────────────────────────── */

/**
 * 리포트 발행일 표기가 소스마다 다르다(실측):
 *  네이버 `26.08.03` / 씽크풀 `[08/03]` / SEC·브로커 액션 `2026-07-14 11:17:59`.
 */
function reportDate(raw: string): { ms: number | null; label: string } {
  const text = raw.trim();
  if (!text) return { ms: null, label: "" };

  const yy = /^(\d{2})\.(\d{2})\.(\d{2})$/.exec(text);
  if (yy) {
    const ms = new Date(2000 + Number(yy[1]), Number(yy[2]) - 1, Number(yy[3])).getTime();
    return { ms, label: formatShortDate(ms) };
  }
  const mmdd = /^(\d{1,2})\/(\d{1,2})$/.exec(text);
  if (mmdd) {
    const now = new Date();
    let ms = new Date(now.getFullYear(), Number(mmdd[1]) - 1, Number(mmdd[2])).getTime();
    // 연도가 없는 표기라 연말·연초 경계에서 미래로 튄다 — 60일 넘게 앞서면 작년.
    if (ms - now.getTime() > 60 * 86_400_000) {
      ms = new Date(now.getFullYear() - 1, Number(mmdd[1]) - 1, Number(mmdd[2])).getTime();
    }
    return { ms, label: formatShortDate(ms) };
  }
  const ms = parsePanelTime(text) ?? parsePanelTime(text.slice(0, 10));
  if (ms != null) return { ms, label: formatShortDate(ms) };
  return { ms: null, label: text };
}

/** `[08/03] [리포트 브리핑]SK하이닉스, '제목' 목표가 3,300,000원 - 현대차증권` */
const THINKPOOL_BRIEFING =
  /^\[(\d{1,2}\/\d{1,2})\]\s*\[리포트 브리핑\]\s*(.*?)\s*목표가\s*([\d,]+)\s*원\s*-\s*(.+)$/;

/** 미장 브로커 액션 코드 → 화면 문구(소스가 쓰는 3종). */
const ACTION_LABELS: Record<string, string> = {
  main: "유지",
  init: "신규",
  reit: "재확인",
  up: "상향",
  down: "하향",
};

type ReportRow = DeskStockInfo["reports"][number] & { sortAt: number };

/** sortAt 는 정렬 전용 — 계약 밖 필드라 내보내기 전에 뗀다. */
function stripSort(rows: ReportRow[], limit: number): DeskStockInfo["reports"] {
  return [...rows]
    .sort((a, b) => b.sortAt - a.sortAt)
    .slice(0, limit)
    .map((row) => {
      const out: DeskStockInfo["reports"][number] & { sortAt?: number } = { ...row };
      delete out.sortAt;
      return out;
    });
}

function buildKrReports(panel: ContextPanelResponse): DeskStockInfo["reports"] {
  const entries = panelEntries(panel, "report_entries");
  const rows: ReportRow[] = [];

  for (const entry of entries) {
    const link = (entry.link ?? "").trim();
    const title = (entry.title ?? "").trim();

    // (1) 네이버 증권사 리포트 — 증권사/발행일/조회수/PDF 원문이 있다.
    //     **목표주가는 응답에 없다** → `target`/`rate` 를 아예 싣지 않는다.
    if (/naver/i.test(entry.source ?? "") && (entry.broker ?? "").trim() && link) {
      const { ms, label } = reportDate(entry.published_at ?? "");
      rows.push({
        sortAt: ms ?? 0,
        date: label,
        broker: (entry.broker ?? "").trim(),
        title,
        href: link,
      });
      continue;
    }

    // (2) 씽크풀 리포트 브리핑 — 제목 안에 목표주가와 증권사가 들어 있다.
    //     목표가는 실측값이지만 **괴리율(rate)은 현재가가 있어야 나오는 값**이라
    //     이 도메인에서는 계산하지 않는다(0% 로 메우지 않고 생략).
    //     링크는 글 원문이 아니라 **종목 허브**다(실측: 씽크풀 엔트리 12건이
    //     전부 `https://www.thinkpool.com/item/000660` / `.../trend` 둘 중 하나).
    //     그래서 `hrefIsHub` 를 세운다 — 화면이 「원문 열기」로 그리면 안 된다.
    const briefing = THINKPOOL_BRIEFING.exec(title);
    if (briefing && link) {
      const { ms, label } = reportDate(briefing[1]);
      const quoted = /[‘'"“]([^’'"”]+)[’'"”]/.exec(briefing[2]);
      rows.push({
        sortAt: ms ?? 0,
        date: label,
        broker: briefing[4].trim(),
        title: (quoted?.[1] ?? briefing[2]).trim(),
        target: `${briefing[3].trim()}원`,
        href: link,
        hrefIsHub: true,
      });
    }
  }

  return stripSort(rows, 15);
}

function buildUsReports(panel: ContextPanelResponse, ticker: string): DeskStockInfo["reports"] {
  const entries = panelEntries(panel, "report_entries");
  // 액션 항목에는 링크가 없다(`action_entries[].link` 전건 빈 문자열) — 소스가
  // 실제로 준 커버리지 페이지를 쓰고, 그것도 없으면 심볼 analysis 허브로 간다.
  const coverage =
    entries.map((e) => (e.link ?? "").trim()).find((link) => /finance\.yahoo\.com/i.test(link)) ??
    `https://finance.yahoo.com/quote/${encodeURIComponent(ticker)}/analysis/`;

  const rows: ReportRow[] = [];
  for (const entry of entries) {
    for (const action of entry.action_entries ?? []) {
      const broker = (action.broker ?? "").trim();
      // 이전 context 캐시의 추천 인원·실적 행에는 증권사 대신 period=가 있다.
      if (!broker || ![action.action, action.from_grade, action.to_grade].some(value => value?.trim())) continue;
      const { ms, label } = reportDate(action.published_at ?? "");
      const from = (action.from_grade ?? "").trim();
      const to = (action.to_grade ?? "").trim();
      const verb = ACTION_LABELS[(action.action ?? "").trim()] ?? (action.action ?? "").trim();
      const grade = from && to && from !== to ? `${from} → ${to}` : to || from;
      // per-item 링크가 없으면 커버리지(목록) 페이지로 보내되 **그 사실을 표시**
      // 한다 — 링크가 살아 있다는 이유로 목록을 원문인 척 내보내지 않는다.
      const perItem = (action.link ?? "").trim();
      rows.push({
        sortAt: ms ?? 0,
        date: label,
        broker,
        title: [verb, grade].filter(Boolean).join(" · ") || "등급 변경",
        // 미장 소스는 목표주가를 싣지 않는다 — target/rate 는 생략한다.
        href: perItem || coverage,
        ...(perItem ? {} : { hrefIsHub: true }),
      });
    }
  }
  return stripSort(rows, 15);
}

/* ── 매퍼 본체 ─────────────────────────────────────────────────────────── */

function settledPanel(
  result: PromiseSettledResult<ContextPanelResponse>,
  label: string,
  notes: string[],
): ContextPanelResponse | null {
  if (result.status === "fulfilled") {
    notes.push(...panelNotes(result.value, label));
    return result.value;
  }
  const reason = koreanOnlyText(result.reason instanceof Error ? result.reason.message : "");
  notes.push(reason ? `${label} 조회 실패: ${reason}` : `${label} 조회 실패`);
  return null;
}

/* ── 비주식 상품: 미장 공통 항목만 보조 병합 ───────────────────────────── */

/**
 * 미장 ETF/ETN 은 KIS 원천을 부르지 않는다(U5). 대신 이미 받은
 * `company-overview` 에서 **주식 지표가 아닌 공통 항목**만 상품 정보 카드에
 * 보탠다. PER·선행 PER·PBR·EPS·베타 같은 주식 지표는 ETF 판단에 쓰지 않는다.
 */
const US_ETF_COMMON_LABELS = new Set(["종목명", "시가총액", "52주 최고", "52주 최저", "200일 평균"]);

export function mergeUsEtfOverviewFacts(
  product: DeskProductInfo,
  overview: ContextPanelResponse | null,
): DeskProductInfo {
  if (!overview) return product;
  const existing = new Set(product.facts.map((fact) => fact.label));
  const added = buildFacts(overview, "us")
    .filter((fact) => US_ETF_COMMON_LABELS.has(fact.label) && !existing.has(fact.label))
    .map((fact) => ({ key: `overview:${fact.label}`, label: fact.label, value: fact.value, status: "available" as const }));
  return added.length === 0 ? product : { ...product, facts: [...product.facts, ...added] };
}

export async function fetchContextStockInfo(
  market: ContextMarket,
  ticker: string,
  signal?: AbortSignal,
): Promise<DeskDomainPatch> {
  // 네 패널 + 상품 정보 병렬 — 하나가 늦거나 죽어도 나머지는 화면에 닿는다.
  const [overviewResult, officialResult, reportsResult, financialsResult, productResult] = await Promise.allSettled([
    loadContextPanel(market, ticker, "company-overview", signal),
    loadContextPanel(market, ticker, "official", signal),
    loadContextPanel(market, ticker, "reports", signal),
    loadContextPanel(market, ticker, "financials", signal),
    getDeskProductInfo(market, ticker, signal ? { signal } : {}),
  ]);

  const notes: string[] = [];
  const overview = settledPanel(overviewResult, CONTEXT_PANEL_LABELS["company-overview"], notes);
  const official = settledPanel(officialResult, CONTEXT_PANEL_LABELS.official, notes);
  const reportsPanel = settledPanel(reportsResult, CONTEXT_PANEL_LABELS.reports, notes);
  const financialsPanel = settledPanel(financialsResult, CONTEXT_PANEL_LABELS.financials, notes);
  const productInfo = productResult.status === "fulfilled" ? productResult.value : null;
  const isNonStock = productInfo != null && productInfo.productType !== "stock";

  const financialSourceBadges = summaryFinancialSourceBadges(financialsPanel);
  const stockInfo: DeskStockInfo = {
    facts: overview ? buildFacts(overview, market) : [],
    financials: [...(financialsPanel ? buildSummaryFinancials(financialsPanel, market) : []), ...disclosureRatioRows(financialsPanel)],
    financialRatioBasis: disclosureRatioBasis(financialsPanel),
    ...(financialSourceBadges.length > 0 ? { financialSourceBadges } : {}),
    filings: official ? buildFilings(official) : [],
    reports: reportsPanel
      ? market === "kr"
        ? buildKrReports(reportsPanel)
        : buildUsReports(reportsPanel, ticker)
      : [],
    ...(productInfo
      ? { productInfo: isNonStock && market === "us" ? mergeUsEtfOverviewFacts(productInfo, overview) : productInfo }
      : {}),
  };

  const filled =
    stockInfo.facts.length + stockInfo.financials.length + stockInfo.filings.length + stockInfo.reports.length;
  if (filled === 0 && !isNonStock) {
    throw new Error(notes[0] ?? "기업정보 패널이 모두 비어 있습니다");
  }

  const empties: string[] = [];
  if (stockInfo.facts.length === 0) empties.push("기업개요");
  if (stockInfo.financials.length === 0) empties.push("재무 요약");
  if (stockInfo.filings.length === 0) empties.push("공시");
  if (stockInfo.reports.length === 0) empties.push("증권사 리포트");
  if (empties.length > 0) notes.push(`미제공: ${empties.join(" · ")}`);
  if (stockInfo.reports.some((r) => r.target == null)) {
    notes.push("일부 리포트 목표주가 미제공 · 괴리율 미산출");
  }
  // 커뮤니티 패널이 permalink 부재를 열 머리 note 로 밝히는 것과 같은 규약 —
  // 목록 페이지로 대체한 건수를 카드 부제에 그대로 노출한다.
  const hubOnly = stockInfo.reports.filter((r) => r.hrefIsHub).length;
  if (hubOnly > 0) {
    notes.push(`리포트 링크 없음 ${hubOnly}건 — 커버리지·종목 목록 페이지로 연결`);
  }

  return { overlay: { stockInfo }, partialNote: notes.join(" · ") || undefined };
}
