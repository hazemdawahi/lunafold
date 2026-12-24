import { useLayoutEffect } from "react";
import { holdOpening } from "../opening.ts";

/**
 * The first moment of a start without a copy of last time, while the page asks the hub who is signed in. It draws nothing:
 * the opening of index.html stays while it is here (ui/opening.ts), with the moon, and after 2 seconds what it waits for.
 */
export function Splash() {
  useLayoutEffect(holdOpening, []);
  return <div data-slot="splash" className="fixed inset-0" />;
}
