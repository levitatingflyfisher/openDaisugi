// PandoR2, the conversation memory, in pi. A pi extension of its own, apart
// from the warden's, so the memory can be left out or swapped for another.
//
// - session_start (a new session) reads `daisugi pando context`: the view,
//   the note on the tools and the ask for the reply's own line. The next
//   prompt carries it once, as a stored message, as Claude's SessionStart
//   hook gives it.
// - agent_end sends the run's user and assistant messages to
//   `daisugi pando hook` as a Turn event. The hook logs each once, into the
//   branch the marker or the folder names; a worker logs nothing.
// - recall, zoom, view and date are `daisugi pando serve`, registered with
//   pi's built-in MCP support (docs/mcp.md, docs/extensions.md "MCP
//   Servers", pi 1.5.2), as mcp__pando__recall and so on. The server reads
//   the same scope as the hook: a lead its branch, a worker nothing.
//
// Every call runs DAISUGI (below: `daisugi` from PATH, or the absolute path
// `daisugi install --harness pi` writes there), in the session's working
// dir and with pi's own environment, so the branch and worker markers a pane was
// started with reach the memory. Nothing here ever throws into pi: a
// failed call costs the memory a turn, never the chat.
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";
import { spawn } from "node:child_process";

// The daisugi binary. Install replaces this one line's string with the
// absolute path of the daisugi that installed it.
const DAISUGI = "daisugi";

const CALL_TIMEOUT_MS = 10000;

interface TurnMsg {
  role: "user" | "assistant";
  text: string;
  at_ms: number;
}

// The words of a message: a string, or its text parts joined. Thinking,
// tool calls and images are left out.
function textOf(content: unknown): string {
  if (typeof content === "string") return content;
  if (!Array.isArray(content)) return "";
  return content
    .filter((p: any) => p && p.type === "text" && typeof p.text === "string")
    .map((p: any) => p.text)
    .join("\n");
}

// The user and assistant messages of a run, as a Turn event carries them.
function turnMessages(messages: unknown): TurnMsg[] {
  if (!Array.isArray(messages)) return [];
  const out: TurnMsg[] = [];
  for (const m of messages as any[]) {
    if (!m || (m.role !== "user" && m.role !== "assistant")) continue;
    if (m.role === "assistant" && m.stopReason === "pending") continue;
    const text = textOf(m.content);
    if (!text.trim() || !Number.isFinite(m.timestamp)) continue;
    out.push({ role: m.role, text, at_ms: Math.trunc(m.timestamp) });
  }
  return out;
}

// runDaisugi runs `daisugi ...args` and resolves with its stdout, or "" on
// any failure. It never rejects.
function runDaisugi(args: string[], opts: { cwd?: string; input?: string; env?: NodeJS.ProcessEnv } = {}): Promise<string> {
  return new Promise((resolve) => {
    let out = "";
    let done = false;
    const finish = (v: string) => {
      if (done) return;
      done = true;
      resolve(v);
    };
    try {
      const child = spawn(DAISUGI, args, {
        cwd: opts.cwd || undefined,
        env: opts.env || process.env,
        stdio: ["pipe", "pipe", "ignore"],
      });
      const timer = setTimeout(() => {
        child.kill();
        finish("");
      }, CALL_TIMEOUT_MS);
      child.stdout.on("data", (b: Buffer) => (out += b.toString("utf8")));
      child.on("error", () => {
        clearTimeout(timer);
        finish("");
      });
      child.on("close", (code: number) => {
        clearTimeout(timer);
        finish(code === 0 ? out : "");
      });
      child.stdin.on("error", () => {});
      child.stdin.end(opts.input ?? "");
    } catch {
      finish("");
    }
  });
}

// logTurn sends one run's messages to the hook as a Turn event.
async function logTurn(sessionId: string, cwd: string, messages: unknown, env?: NodeJS.ProcessEnv): Promise<void> {
  const msgs = turnMessages(messages);
  if (!sessionId || msgs.length === 0) return;
  const ev = { hook_event_name: "Turn", harness: "pi", session_id: sessionId, cwd, messages: msgs };
  await runDaisugi(["pando", "hook"], { cwd, input: JSON.stringify(ev), env });
}

// The view a new session starts with, or "" when the memory has none (a
// worker, an empty store, or no daisugi).
async function viewContext(cwd: string, env?: NodeJS.ProcessEnv): Promise<string> {
  return (await runDaisugi(["pando", "context"], { cwd, env })).trim();
}

export default function (pi: ExtensionAPI) {
  pi.registerMcpServer("pando", {
    command: DAISUGI,
    args: ["pando", "serve"],
    exposure: "direct",
    description: "PandoR2, the memory of every chat: recall where words were said, zoom into a node, the view, the date.",
  } as any);

  // The view waits here for the first prompt of a new session.
  let pending: Promise<string> | null = null;

  pi.on("session_start", (event: any, ctx: any) => {
    // A resumed or forked session holds its first view already.
    pending = event?.reason === "startup" || event?.reason === "new" ? viewContext(ctx?.cwd || process.cwd()) : null;
  });

  pi.on("before_agent_start", async () => {
    if (!pending) return undefined;
    const text = await pending;
    pending = null;
    if (!text) return undefined;
    return { message: { customType: "pando-context", content: text, display: false } };
  });

  pi.on("agent_end", async (event: any, ctx: any) => {
    let sid = "";
    try {
      sid = ctx?.sessionManager?.getSessionId?.() || "";
    } catch {
      sid = "";
    }
    await logTurn(sid, ctx?.cwd || process.cwd(), event?.messages);
  });
}

export { logTurn, textOf, turnMessages, viewContext };
