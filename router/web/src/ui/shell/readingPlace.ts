import { useEffect, type RefObject } from "react";

// The place in an open document is a paragraph, not a number of pixels: when the window crosses 768 px or a phone
// turns, the document gets another width, its lines wrap anew, and the same scrollTop would show another part of it.
// So the first block in view is noted as the reader scrolls, and after the width changed it is put back where it was.

/** The blocks of a document a reader keeps a place at; the deepest one in view counts (a list item, not the list). */
const BLOCKS = "p, h1, h2, h3, h4, h5, h6, li, pre, blockquote, tr, hr, img, figure, dt, dd";

interface Place {
  /** The first block in view and how far below the scroller's top it stood (less than 0: cut by the top). */
  block: Element | null;
  offset: number;
  /** Without a block (an image, a plain preview): the share of the way down. */
  share: number;
}

function firstInView(scroller: HTMLElement): Place {
  const top = scroller.getBoundingClientRect().top;
  const max = scroller.scrollHeight - scroller.clientHeight;
  const share = max > 0 ? scroller.scrollTop / max : 0;
  let block: Element | null = null;
  for (const el of scroller.querySelectorAll(BLOCKS)) {
    const r = el.getBoundingClientRect();
    if (r.height === 0 || r.bottom <= top + 1) continue;
    // The first one in view, or a deeper one inside it that is in view too.
    if (block === null || block.contains(el)) block = el;
    else break;
  }
  return { block, offset: block ? block.getBoundingClientRect().top - top : 0, share };
}

/** Keeps the reading place of `scroller` (the element that scrolls the document) across changes of its width. */
export function useReadingPlace(scroller: RefObject<HTMLElement | null>): void {
  useEffect(() => {
    const el = scroller.current;
    if (!el) return;
    let place: Place | null = null;
    let width = el.clientWidth;
    let frame = 0;
    const note = () => {
      frame = 0;
      // A new width whose layout the observer below has not seen yet (it runs after this frame's layout): the place
      // noted before is the one to put back, not what the new width shows at the old scrollTop.
      if (el.clientWidth !== width) return;
      place = el.scrollTop > 0 ? firstInView(el) : null;
    };
    const onScroll = () => {
      if (frame === 0) frame = requestAnimationFrame(note);
    };
    // Called after the new layout and before it is painted: the place is put back before anyone sees it move.
    const resized = new ResizeObserver(() => {
      if (el.clientWidth === width) return;
      width = el.clientWidth;
      if (!place) return;
      if (place.block?.isConnected && el.contains(place.block)) {
        el.scrollTop += place.block.getBoundingClientRect().top - el.getBoundingClientRect().top - place.offset;
      } else {
        el.scrollTop = place.share * (el.scrollHeight - el.clientHeight);
      }
    });
    el.addEventListener("scroll", onScroll, { passive: true });
    resized.observe(el);
    return () => {
      el.removeEventListener("scroll", onScroll);
      resized.disconnect();
      if (frame !== 0) cancelAnimationFrame(frame);
    };
  }, [scroller]);
}
