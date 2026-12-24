import { lessMotion } from "../device.ts";
import { TABS, useNavBadges } from "./nav.ts";
import { NavCount } from "./NavCount.tsx";

/** A second tap on the open place goes to the top of its list, as a phone's own apps do. */
function toTop(): void {
  document.querySelector('[data-slot="app-main"] [data-slot="page-scroll"]')?.scrollTo({ top: 0, behavior: lessMotion() ? "auto" : "smooth" });
}

/**
 * The phone's three places, as a pill over the page: the list goes on under it and fades out behind it while there is more
 * of it (index.css). It goes while the keyboard is open.
 */
export function BottomTabs({ active }: { active: string }) {
  const badges = useNavBadges();
  return (
    <nav
      aria-label="Main"
      data-slot="bottom-tabs"
      className="pointer-events-none absolute inset-x-0 bottom-0 z-20 pr-[calc(env(safe-area-inset-right)+var(--gutter))] pb-[max(12px,env(safe-area-inset-bottom))] pl-[calc(env(safe-area-inset-left)+var(--gutter))] in-data-[keyboard=open]:hidden"
    >
      <div className="pointer-events-auto relative grid grid-cols-3 rounded-[32px] bg-(--tabs) p-[5px] shadow-[var(--edge),var(--lift)]">
        {TABS.map((t) => {
          const n = badges[t.id] ?? 0;
          const on = active === t.id;
          return (
            <a
              key={t.id}
              href={t.href}
              aria-label={n > 0 ? `${t.label}, ${n} ${n === 1 ? "needs" : "need"} you` : undefined}
              aria-current={on ? "page" : undefined}
              onClick={on ? toTop : undefined}
              className="relative flex min-h-[54px] min-w-0 flex-col items-center justify-center gap-0.5 rounded-[27px] type-label leading-tight font-semibold text-muted-foreground outline-none press focus-visible:ring-[3px] focus-visible:ring-ring/60 focus-visible:ring-inset aria-[current=page]:bg-accent aria-[current=page]:text-foreground"
            >
              <t.icon aria-hidden="true" className="size-[21px]" strokeWidth={1.8} />
              {n > 0 ? <NavCount n={n} shown={!on} className="absolute top-1 left-[calc(50%+4px)]" /> : null}
              {t.label}
            </a>
          );
        })}
      </div>
    </nav>
  );
}
