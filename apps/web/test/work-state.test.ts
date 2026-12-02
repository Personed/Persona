import type { ChatMessage } from "@persona/agent/messages";
import type { ChatView } from "@persona/agent/view";
import { expect, test } from "vitest";
import { workTurns } from "../src/features/chat/work-state.ts";

function message(fields: Partial<ChatMessage>): ChatMessage {
  return {
    id: crypto.randomUUID(),
    role: "assistant",
    content: [],
    stopped: false,
    ...fields,
  } as ChatMessage;
}

test("standalone evidence delivery does not create an empty work record", () => {
  const user = message({
    role: "user",
    turnId: "turn",
    content: [{ type: "text", text: "Run", key: "input" }],
  });
  const failure = message({
    turnId: "turn",
    stopReason: "error",
    error: "quota",
  });
  const evidence = message({
    role: "toolResult",
    notice: { text: "Evidência de execução pronta" },
  });
  const turns = workTurns({
    messages: [user, failure, evidence],
  } as ChatView);
  expect(turns).toHaveLength(1);
  expect(turns[0]?.id).toBe("turn");
});
