// Messaging (messaging epic 9/11) — Control → Messaging.
import { createFileRoute } from "@tanstack/react-router";

import { MessagingScreen } from "@/components/messaging/MessagingScreen";

export const Route = createFileRoute("/messaging")({
  component: MessagingScreen,
});