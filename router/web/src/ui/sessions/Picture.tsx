import { useEffect, useState, type ReactNode } from "react";
import { ImageOff } from "lucide-react";
import { loadPicture, pictureHere, type PictureSource } from "../../state/pictures.ts";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";
import { part } from "../shell/part.tsx";

// A picture in a session. Its frame has its height before the picture is there, so nothing under it moves; a tap shows
// it as large as the window. A tall one (a phone's screen) shows its top.

/** A picture of a record, or one that this page has and the hub does not have yet (`here`: its address, once there is one). */
export type Shot = PictureSource & { here?: string | null };

/** The picture's address: at once for one that was loaded before. */
function usePicture({ sessionId, uri, data, mimeType, here }: Shot): { url: string | null; failed: boolean } {
  const [state, setState] = useState<{ url: string | null; failed: boolean }>({ url: null, failed: false });
  const known = here ?? pictureHere({ sessionId, uri, data, mimeType });
  const wanted = here === undefined && known === null;
  useEffect(() => {
    if (!wanted) return;
    let live = true;
    loadPicture({ sessionId, uri, data, mimeType }).then(
      (url) => live && setState({ url, failed: false }),
      () => live && setState({ url: null, failed: true }),
    );
    return () => void (live = false);
  }, [wanted, sessionId, uri, data, mimeType]);
  return known ? { url: known, failed: false } : state;
}

/** Narrower than this and it is a phone's screen: a whole one would be a stripe. */
const TALL = 0.72;

/** As large as the window: downloaded with the first tap. */
const Whole = part(() => import("./PictureWhole.tsx"), (m) => m.Whole, () => null);

function Lost({ children }: { children: ReactNode }) {
  return (
    <span className="flex h-full items-center gap-2 text-[14.5px] text-muted-foreground md:text-sm">
      <ImageOff aria-hidden="true" className="size-[18px]" />
      {children}
    </span>
  );
}

/** One picture on its own: at the left of the column, and at the right in a message of yours (session.css). */
export function Picture({ source, alt }: { source: Shot; alt: string }) {
  const { url, failed } = usePicture(source);
  const [tall, setTall] = useState(false);
  const [open, setOpen] = useState(false);
  return (
    <div data-slot="picture" className="picture">
      {failed ? (
        <Lost>This picture is gone.</Lost>
      ) : url ? (
        <button type="button" aria-label={`${alt}. Show it larger`} className={cn("picture-button h-fit appear", tall && "overflow-hidden")} onPointerDown={Whole.preload} onClick={() => setOpen(true)}>
          <img
            src={url}
            alt=""
            decoding="async"
            onLoad={(e) => setTall(e.currentTarget.naturalWidth / Math.max(1, e.currentTarget.naturalHeight) < TALL)}
            className={tall ? "h-(--picture) w-[190px]" : "h-auto max-h-(--picture) w-auto"}
          />
        </button>
      ) : (
        <Skeleton className="h-full w-full max-w-[320px] rounded-2xl" />
      )}
      {open && url ? <Whole url={url} alt={alt} onClose={() => setOpen(false)} /> : null}
    </div>
  );
}

/** One of several: a square. */
export function PictureTile({ source, alt }: { source: Shot; alt: string }) {
  const { url, failed } = usePicture(source);
  const [open, setOpen] = useState(false);
  return (
    <>
      <button type="button" disabled={!url} aria-label={`${alt}. Show it larger`} className="picture-tile outline-none press focus-visible:ring-[3px] focus-visible:ring-ring/60" onPointerDown={Whole.preload} onClick={() => setOpen(true)}>
        {url ? <img src={url} alt="" decoding="async" className="appear" /> : failed ? <ImageOff aria-hidden="true" className="absolute inset-0 m-auto size-5 text-muted-foreground" /> : null}
      </button>
      {open && url ? <Whole url={url} alt={alt} onClose={() => setOpen(false)} /> : null}
    </>
  );
}
