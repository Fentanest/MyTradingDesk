import { normalizeDomesticStockCode } from "@/lib/domestic-stock-code";
import { DeskPage } from "@/components/markets/shared/desk";

export default async function MarketsPage({ searchParams }: {
  searchParams: Promise<{ code?: string | string[] }>;
}) {
  const query = await searchParams;
  const code = typeof query.code === "string" ? query.code : "";
  const initialCode = normalizeDomesticStockCode(code);
  return <DeskPage market="kr" otherMarketHref="/markets/overseas-stock" initialCode={initialCode} />;
}
