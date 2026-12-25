import { DeskPage } from "@/components/markets/shared/desk";
import { resolveDeskLandingProduct, resolveDeskQueryCode } from "@/lib/desk-product";

export default async function MarketsPage({ searchParams }: {
  searchParams: Promise<{ code?: string | string[]; symbol?: string | string[]; product_type?: string | string[] }>;
}) {
  const query = await searchParams;
  const code = resolveDeskQueryCode(query);
  const productTypeQuery = typeof query.product_type === "string" ? query.product_type : "";
  const { initialCode, initialProductType } = resolveDeskLandingProduct("us", code, productTypeQuery);
  return <DeskPage market="us" otherMarketHref="/markets" initialCode={initialCode} initialProductType={initialProductType} />;
}
