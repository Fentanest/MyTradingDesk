import { deskDirClass } from "@/components/markets/shared/desk/DeskPanels";
import { formatYmd } from "@/lib/boards/live-boards";
import type { MarketNetBuyData, MarketNetBuyStat } from "./market-net-buy";

function NetBuyStat({ stat }: { stat: MarketNetBuyStat }) {
  return (
    <div className="ds-stat" style={{ gap: 2 }}>
      <span className="ds-stat-label">{stat.label}</span>
      <span
        className={`${stat.sub ? "ds-data-md" : "ds-data-lg"} ${stat.amountEok == null ? "" : deskDirClass(stat.amountEok)}`}
        style={{ fontWeight: stat.sub ? 600 : 700 }}
      >
        {stat.amountEok == null ? "—" : `${stat.amountEok > 0 ? "+" : ""}${stat.amountEok.toLocaleString("ko-KR")}`}
      </span>
      {stat.amountEok == null && (
        <span className="ds-caption">미제공</span>
      )}
    </div>
  );
}

export function MarketNetBuyCard({ data, scope, loading = false }: {
  data: MarketNetBuyData | null;
  scope: string;
  /** 현재 범위의 첫 응답 전 — 실패 문구 대신 「불러오는 중」. */
  loading?: boolean;
}) {
  return (
    <div className="ds-card">
      <div className="ds-row" style={{ marginBottom: "var(--ds-space-sm)", flexWrap: "wrap" }}>
        {/* INV-05: 코스피200 은 시장 전체가 아니다 — 고른 범위를 제목에 쓴다. */}
        <span className="ds-prose-title">{scope} 투자자별 순매수</span>
        {data ? (
          <span className="ds-badge ds-badge--muted">{formatYmd(data.basisDate)} 거래일 기준</span>
        ) : (
          <span className="ds-badge ds-badge--muted">{loading ? "불러오는 중" : "조회 실패"}</span>
        )}
        <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
          순매수 대금 · 억원
        </span>
      </div>
      {/* INV-08: 기관계 세부는 별도 묶음으로 둔다 — 한 격자에 섞으면 모바일 2열에서 계층이 깨진다. */}
      <div className="ds-hero-stats">
        {data?.stats.filter((stat) => !stat.sub).map((stat) => <NetBuyStat key={stat.label} stat={stat} />)}
      </div>
      {data?.stats.some((stat) => stat.sub) ? (
        <div style={{ marginTop: "var(--ds-space-sm)" }} aria-label="기관계 세부">
          <span className="ds-caption">기관계 세부</span>
          <div className="ds-hero-stats" style={{ marginTop: 4 }}>
            {data.stats.filter((stat) => stat.sub).map((stat) => <NetBuyStat key={stat.label} stat={stat} />)}
          </div>
        </div>
      ) : null}
      {!data && !loading && <p className="ds-caption">투자자별 순매수를 불러오지 못했습니다. 잠시 후 다시 조회합니다.</p>}
    </div>
  );
}
