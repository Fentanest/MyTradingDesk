import { WatchBotWorkspacePage } from "@/components/board/watch-bot/WatchBotWorkspacePage";
import { WATCH_BOT_WORKSPACE_KIND } from "@/lib/watch-bot-profile";

export default function WatchBotPage() {
  return <WatchBotWorkspacePage kind={WATCH_BOT_WORKSPACE_KIND} />;
}
