import { deskDirClass } from "@/components/markets/shared/desk/DeskPanels";
import { formatYmd } from "@/lib/boards/live-boards";
import type { MarketNetBuyData } from "./market-net-buy";

export function MarketNetBuyCard({ data, scope, loading = false }: {
  data: MarketNetBuyData | null;
  scope: string;
  /** 현재 범위의 첫 응답 전 — 실패 문구 대신 「불러오는 중」. */
  loading?: boolean;
}) {
  return (
    <div className="ds-card">
      <div className="ds-row" style={{ marginBottom: "var(--ds-space-sm)", flexWrap: "wrap" }}>
        <span className="ds-prose-title">시장 전체 순매수</span>
        {data ? (
          <>
            <span className="ds-badge ds-badge--solid">
              <span className="ds-dot ds-dot--live" />
              실데이터
            </span>
            <span className="ds-badge ds-badge--muted">{formatYmd(data.basisDate)} 거래일 기준</span>
          </>
        ) : (
          <span className="ds-badge ds-badge--muted">{loading ? "불러오는 중" : "조회 실패"}</span>
        )}
        <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
          {scope} · 순매수 대금 · 억원
        </span>
      </div>
      <div className="ds-hero-stats">
        {data?.stats.map((stat) => (
          <div key={stat.label} className="ds-stat" style={{ gap: 2 }}>
            <span className="ds-stat-label">{stat.sub ? `└ ${stat.label}` : stat.label}</span>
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
        ))}
      </div>
      {!data && !loading && <p className="ds-caption">시장 전체 순매수를 불러오지 못했습니다. 잠시 후 다시 조회합니다.</p>}
    </div>
  );
}
