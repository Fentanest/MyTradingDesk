import { WatchBotJobPage as WatchBotJobBoardPage } from "@/components/board/watch-bot/WatchBotJobPage";

export default async function WatchBotJobPage({
  params,
}: {
  params: Promise<{ jobId: string }>;
}) {
  const { jobId } = await params;
  return <WatchBotJobBoardPage jobId={jobId} />;
}
