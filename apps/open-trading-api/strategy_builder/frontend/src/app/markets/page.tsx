import {
  inferDomesticDeskProductType,
  normalizeDeskDomesticSymbol,
} from "@/lib/desk-product";
import { DeskPage } from "@/components/markets/shared/desk";

export default async function MarketsPage({ searchParams }: {
  searchParams: Promise<{ code?: string | string[]; product_type?: string | string[] }>;
}) {
  const query = await searchParams;
  const code = typeof query.code === "string" ? query.code : "";
  const productTypeQuery = typeof query.product_type === "string" ? query.product_type : "";
  // URL 직접 진입도 첫 프레임부터 상품군을 확정해 주문 폼·주식 탭 깜빡임을 0으로 둔다.
  const initialProductType = inferDomesticDeskProductType(code, productTypeQuery);
  const initialCode = normalizeDeskDomesticSymbol(code, initialProductType);
  return <DeskPage market="kr" otherMarketHref="/markets/overseas-stock" initialCode={initialCode} initialProductType={initialProductType} />;
}
