import { useRef } from "react";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import type { PowerButton, PowerSheet } from "../../state/serverPower.ts";
import { useSettled } from "../hooks.ts";
import { Button } from "../kit.tsx";
import { Question } from "./questions.ts";
import { cn } from "@/lib/utils";

/**
 * The one question before a Stop or a Restart: everything that it ends and that does not come back, by name, and one yes for all of it
 * (state/serverPower.ts has the words). What it says follows the server while it is open, and the yes is for what stands there.
 */
export function StopSheet({ sheet, onYes, onClose }: { sheet: PowerSheet; onYes: (yes: PowerButton) => void; onClose: () => void }) {
  // Something else stands there now: a tap that comes at once was for what stood there before.
  const says = sheet.lines.join("\n");
  const first = useRef(says);
  const settled = useSettled(says) || says === first.current;
  return (
    <Question
      title={escapeRemote(sheet.title)}
      onClose={onClose}
      action={
        <Button variant="danger" className={cn(!settled && "pointer-events-none")} onClick={() => settled && onYes(sheet.yes)}>
          {sheet.yes.words}
        </Button>
      }
    >
      {sheet.lines.map((line, i) => (
        <p key={i}>
          <RemoteText text={line} />
        </p>
      ))}
    </Question>
  );
}
