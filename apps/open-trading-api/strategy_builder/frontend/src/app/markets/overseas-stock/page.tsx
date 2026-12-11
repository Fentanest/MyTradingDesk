import { DeskPage } from "@/components/markets/shared/desk";
import { inferDeskProductType, normalizeDeskOverseasSymbol } from "@/lib/desk-product";

export default async function MarketsPage({ searchParams }: {
  searchParams: Promise<{ code?: string | string[]; product_type?: string | string[] }>;
}) {
  const query = await searchParams;
  const code = typeof query.code === "string" ? query.code : "";
  const productTypeQuery = typeof query.product_type === "string" ? query.product_type : "";
  const initialProductType = inferDeskProductType("us", code, productTypeQuery);
  const initialCode = normalizeDeskOverseasSymbol(code, initialProductType);
  return <DeskPage market="us" otherMarketHref="/markets" initialCode={initialCode} initialProductType={initialProductType} />;
}
