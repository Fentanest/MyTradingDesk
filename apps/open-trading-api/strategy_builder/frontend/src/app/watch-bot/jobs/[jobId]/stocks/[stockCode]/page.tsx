import { WatchBotStockPage } from "@/components/board/watch-bot/WatchBotStockPage";

export default async function WatchBotJobStockPage({
  params,
}: {
  params: Promise<{ jobId: string; stockCode: string }>;
}) {
  const { jobId, stockCode } = await params;
  return <WatchBotStockPage jobId={jobId} stockCode={stockCode} />;
}
