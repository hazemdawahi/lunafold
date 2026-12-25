import { useRef } from "react";
import { Search, X } from "lucide-react";
import { Input } from "../kit.tsx";
import { cn } from "@/lib/utils";

/** A search field: what is typed finds things the page holds, as one types. `label` is its name and its hint. */
export function SearchField({ label, value, onChange }: { label: string; value: string; onChange: (text: string) => void }) {
  const input = useRef<HTMLInputElement>(null);
  return (
    <div className="relative">
      <Search aria-hidden="true" strokeWidth={1.8} className="pointer-events-none absolute top-1/2 left-4 size-5 -translate-y-1/2 text-muted-foreground" />
      <Input
        ref={input}
        type="search"
        enterKeyHint="search"
        aria-label={label}
        placeholder={label}
        value={value}
        autoCapitalize="off"
        autoComplete="off"
        spellCheck={false}
        onChange={(e) => onChange(e.currentTarget.value)}
        onKeyDown={(e) => {
          if (e.key !== "Escape" || value === "") return;
          e.preventDefault();
          onChange("");
        }}
        // Room for the button that clears it, once there is something to clear: the hint is whole at 320 px too.
        className={cn("h-12 rounded-full bg-(--bar) pl-12 text-ellipsis sm:h-12 md:h-11 [&::-webkit-search-cancel-button]:hidden", value ? "pr-12" : "pr-4")}
      />
      {value ? (
        <button
          type="button"
          aria-label="Clear the search"
          onClick={() => {
            onChange("");
            input.current?.focus();
          }}
          className="absolute top-1/2 right-1 grid size-10 -translate-y-1/2 place-items-center rounded-full text-muted-foreground outline-none press hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50"
        >
          <X aria-hidden="true" className="size-[18px]" />
        </button>
      ) : null}
    </div>
  );
}
