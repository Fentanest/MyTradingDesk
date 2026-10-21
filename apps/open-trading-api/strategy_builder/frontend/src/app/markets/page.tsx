import { DeskPage } from "@/components/markets/shared/desk";

export default async function MarketsPage({ searchParams }: {
  searchParams: Promise<{ code?: string | string[] }>;
}) {
  const query = await searchParams;
  const code = typeof query.code === "string" ? query.code.trim().toUpperCase() : "";
  const initialCode = /^\d{6}$/.test(code) ? code : "";
  return <DeskPage market="kr" otherMarketHref="/markets/overseas-stock" initialCode={initialCode} />;
}
