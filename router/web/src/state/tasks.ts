import { isObject } from "../lib/isObject.ts";
import type { PlanEntry, ToolState } from "./chatView.ts";

// Claude's own list of tasks: its tools TaskCreate, TaskUpdate and TaskList. While a reply runs the agent sends the list
// as a plan (stream.md §8.6); the transcript has only the calls. Read from them, the plan is still there when the reply
// has ended, and it says the same.

interface Task {
  subject: string;
  /** The same in the words of one who is on it: "Running the tests". */
  active: string;
  status: string;
}

const text = (v: unknown): string => (typeof v === "string" ? v : typeof v === "number" ? String(v) : "");

/** What a tool answered, as one text. */
function answerOf(result: ToolState): string {
  const parts = Array.isArray(result.content) ? result.content.filter(isObject) : [];
  return parts
    .map((p) => (isObject(p.content) ? text(p.content.text) : ""))
    .join("\n")
    .trim();
}

export class TaskList {
  private tasks = new Map<string, Task>();

  /** Takes one call and what came back of it. True when the list says something else now. */
  take(call: ToolState | null, result: ToolState): boolean {
    if (result.status === "failed") return false;
    const input = isObject(call?.rawInput) ? call.rawInput : {};
    switch (text(call?.title)) {
      case "TaskCreate": {
        const made = /^Task #(\S+) created successfully: (.+)$/.exec(answerOf(result));
        if (made) this.tasks.set(made[1]!, { subject: made[2]!, active: text(input.activeForm), status: "pending" });
        return made !== null;
      }
      case "TaskUpdate": {
        const id = text(input.taskId);
        const was = this.tasks.get(id);
        if (!id || /^(?:Task #\S+ not found|Failed to delete task)$/.test(answerOf(result))) return false;
        if (input.status === "deleted") return this.tasks.delete(id);
        const subject = text(input.subject) || was?.subject;
        // Made before the part of the session that is loaded: without its words it is no line of a plan.
        if (!subject) return false;
        this.tasks.set(id, { subject, active: text(input.activeForm) || (was?.active ?? ""), status: text(input.status) || (was?.status ?? "pending") });
        return true;
      }
      case "TaskList": {
        const all = new Map<string, Task>();
        for (const line of answerOf(result).split("\n")) {
          const m = /^#(\S+) \[(pending|in_progress|completed)\] (.+?)(?: \([^()]*\))?(?: \[blocked by [^\]]*\])?$/.exec(line);
          if (!m) return false;
          all.set(m[1]!, { subject: m[3]!, active: this.tasks.get(m[1]!)?.active ?? "", status: m[2]! });
        }
        this.tasks = all;
        return true;
      }
      default:
        return false;
    }
  }

  get entries(): PlanEntry[] {
    return [...this.tasks.values()].map((t) => ({ content: t.status === "in_progress" && t.active ? t.active : t.subject, status: t.status, priority: "medium" }));
  }
}
