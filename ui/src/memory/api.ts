import { goneOk, serverMessage } from "../http";
import type { TurnMemory } from "../turns";

/**
 * The reader's standing instructions: one read for the page, one delete for
 * the page's × and for the undo under an answer, and the two answers to the
 * card a turn offers a rule on. A rule is given in chat, where the question
 * is understood, and kept only on Remember.
 */
export type Memory = {
  id: number;
  text: string;
  /** The project or repository the rule is limited to; absent is everywhere. */
  scope?: string;
  /** False when the scope no longer names anything indexed: the rule then
   * holds everywhere, and the page says so. */
  scope_live: boolean;
  /** The thread the rule was said in, while that turn exists. */
  thread_id?: string;
  created_at: string;
};

export type MemoryPage = {
  /** False on a deployment that keeps no memory (BACKEND_MEMORY=false). */
  enabled: boolean;
  memories: Memory[];
};

export async function listMemories(): Promise<MemoryPage> {
  const res = await fetch("/api/memory");
  if (!res.ok) throw new Error(`memory: ${res.status}`);
  const page = (await res.json()) as MemoryPage;
  return {
    enabled: page.enabled === true,
    memories: Array.isArray(page.memories) ? page.memories : [],
  };
}

/** Remember on a turn's card: what was kept, or why not (a full memory says
 * so in the turn's language). Throws only when the server could not be
 * reached; the card then stays as it was. */
export async function acceptMemory(
  messageId: number,
): Promise<{ memory: TurnMemory } | { error: string }> {
  const res = await fetch(`/api/messages/${messageId}/memory`, {
    method: "POST",
  });
  if (!res.ok) return { error: await serverMessage(res) };
  // eslint-disable-next-line @typescript-eslint/no-explicit-any -- read defensively, field by field
  const m: any = await res.json();
  return {
    memory: {
      id: m?.id ?? null,
      text: m?.text ?? "",
      scope: m?.scope ?? "",
      replaced: m?.replaced ?? [],
      removed: m?.removed ?? [],
      scopeDropped: m?.scope_dropped ?? "",
    },
  };
}

/** No on a turn's card. True when the card is gone, whether this call
 * dropped it or another tab decided it already. */
export async function declineMemory(messageId: number): Promise<boolean> {
  const res = await fetch(`/api/messages/${messageId}/memory`, {
    method: "DELETE",
  });
  return goneOk(res);
}

/** True when the rule is gone, whether this call removed it or it already
 * was: both are what the reader asked for. */
export async function forgetMemory(id: number): Promise<boolean> {
  const res = await fetch(`/api/memory/${id}`, { method: "DELETE" });
  return goneOk(res);
}
