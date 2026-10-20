import { DeskPage } from "@/components/markets/shared/desk";

export default async function MarketsPage({ searchParams }: {
  searchParams: Promise<{ code?: string | string[] }>;
}) {
  const query = await searchParams;
  const code = typeof query.code === "string" ? query.code.trim().toUpperCase() : "";
  const initialCode = /^[A-Z][A-Z0-9.\-]{0,15}$/.test(code) ? code : "";
  return <DeskPage market="us" otherMarketHref="/markets" initialCode={initialCode} />;
}
