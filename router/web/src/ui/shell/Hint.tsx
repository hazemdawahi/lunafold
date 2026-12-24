import { RemoteText } from "../../render/remoteText.tsx";
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@/components/ui/tooltip";

/**
 * The name of an icon beside it (shadcn/ui's Tooltip). `at` is the icon's own button or link: it stays as it is, and the
 * tooltip hangs on an empty box in its place. It is for the eye alone, as the button has its name already.
 */
export function Hint({ at, side, onGone }: { at: HTMLElement; side: "right" | "bottom"; onGone: () => void }) {
  const { left, top, width, height } = at.getBoundingClientRect();
  return (
    <TooltipProvider>
      <Tooltip open onOpenChange={(open) => !open && onGone()}>
        <TooltipTrigger asChild>
          <span aria-hidden="true" className="pointer-events-none fixed" style={{ left, top, width, height }} />
        </TooltipTrigger>
        <TooltipContent side={side}>
          <RemoteText text={at.dataset.hint} />
        </TooltipContent>
      </Tooltip>
    </TooltipProvider>
  );
}
