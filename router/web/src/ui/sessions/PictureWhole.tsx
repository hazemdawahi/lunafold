import { Dialog as DialogPrimitive } from "radix-ui";
import { X } from "lucide-react";
import { Dialog, DialogOverlay, DialogPortal, DialogTitle } from "@/components/ui/dialog";

// A picture as large as the window (Picture.tsx). A tap anywhere closes it.

export function Whole({ url, alt, onClose }: { url: string; alt: string; onClose: () => void }) {
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogPortal>
        <DialogOverlay className="bg-black/80" />
        <DialogPrimitive.Content data-slot="picture-whole" aria-describedby={undefined} className="fixed inset-0 z-50 grid cursor-zoom-out place-items-center p-3 outline-none appear md:p-8" onClick={onClose}>
          <DialogTitle className="sr-only">{alt}</DialogTitle>
          <img src={url} alt={alt} className="max-h-full max-w-full rounded-lg object-contain" />
          <DialogPrimitive.Close aria-label="Close" className="absolute top-[calc(env(safe-area-inset-top)+0.75rem)] right-3 grid size-11 place-items-center rounded-full bg-black/55 text-white outline-none press focus-visible:ring-[3px] focus-visible:ring-white/70">
            <X className="size-5" />
          </DialogPrimitive.Close>
        </DialogPrimitive.Content>
      </DialogPortal>
    </Dialog>
  );
}
