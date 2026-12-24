import type { ReactNode } from "react";

/** What a row of Settings says: in one line where the page has 672 px of room, else `more` has a line of its own. */
export function RowWords({ more, children }: { more: ReactNode; children: ReactNode }) {
  return (
    <span className="block min-w-0 @2xl/page:truncate">
      <span className="block truncate @2xl/page:inline">{children}</span>
      <span className="hidden @2xl/page:inline">, </span>
      <span data-slot="row-more" className="block truncate first-letter:uppercase @2xl/page:inline">
        {more}
      </span>
    </span>
  );
}
