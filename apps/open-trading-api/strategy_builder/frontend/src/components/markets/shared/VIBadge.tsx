"use client";

import { cn } from "@/lib/utils";
import type { LsRealtimeVI } from "@/lib/api/market";

// VI는 실제 발동 중일 때만 표시한다. 수신 검증 상태는 거래 화면에 노출하지 않는다.
export function VIBadge({
  vi,
  className,
}: {
  vi?: LsRealtimeVI | null;
  unverified?: boolean;
  className?: string;
}) {
  if (!vi?.active) return null;
  const kind = ({ static: "정적 VI 발동", dynamic: "동적 VI 발동", 정적: "정적 VI 발동", 동적: "동적 VI 발동" } as Record<string, string>)[vi.kind ?? ""] ?? "VI 발동";
  const title = [
    "변동성완화장치 발동",
    vi.trg_price ? `발동가 ${vi.trg_price}` : "",
    vi.time ? `${vi.time}` : "",
  ]
    .filter(Boolean)
    .join(" · ");
  return (
    <span
      title={title}
      className={cn(
        "inline-flex items-center gap-1 whitespace-nowrap rounded-full border border-rose-300 bg-rose-50 px-2 py-0.5 text-[11px] font-bold text-rose-700",
        className,
      )}
    >
      <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-rose-500" />
      {kind}
    </span>
  );
}

export default VIBadge;
