import type { ComponentProps, ReactNode } from "react";
import { ActionButton } from "../kit.tsx";
import { cn } from "@/lib/utils";

/** The choices of a question where each says what it means: under each other on a phone, beside each other where there is room, four two by two. */
export function AnswerChoices({ className, ...props }: ComponentProps<"div">) {
  return <div data-slot="answers" className={cn("grid gap-2.5 @2xl/page:grid-cols-[repeat(auto-fit,minmax(12.5rem,1fr))] @2xl/page:has-[>:nth-child(4)]:grid-cols-2", className)} {...props} />;
}

/** One such choice: its name, and under it what it means. All of it is the button. */
export function AnswerChoice({ label, note, onClick, busy, disabled }: Pick<ComponentProps<typeof ActionButton>, "onClick" | "busy" | "disabled"> & { label: ReactNode; note?: ReactNode }) {
  return (
    <ActionButton
      onClick={onClick}
      busy={busy}
      disabled={disabled}
      className="flex min-h-12 min-w-0 flex-col items-start gap-0.5 rounded-2xl bg-secondary px-4 py-3 text-left text-secondary-foreground outline-none press disabled:opacity-50 [&>.spinner[aria-hidden]]:hidden! hover:bg-[color-mix(in_oklab,var(--foreground)_9%,var(--secondary))] focus-visible:ring-[3px] focus-visible:ring-ring/60"
    >
      <span className="type-row font-semibold [overflow-wrap:anywhere]">{label}</span>
      {note ? <span className="type-quiet text-muted-foreground [overflow-wrap:anywhere]">{note}</span> : null}
    </ActionButton>
  );
}
