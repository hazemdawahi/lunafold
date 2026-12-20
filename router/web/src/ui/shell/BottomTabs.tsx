import { TABS, useNavBadges } from "./nav.ts";

/** The phone's tab bar: one screen at a time, four tabs at the bottom. */
export function BottomTabs({ active }: { active: string }) {
  const badges = useNavBadges();
  return (
    <nav aria-label="Main" data-slot="bottom-tabs" className="flex shrink-0 border-t bg-card pb-[env(safe-area-inset-bottom)] dark:bg-[#110e1e]">
      {TABS.map((t) => {
        const n = badges[t.id] ?? 0;
        return (
          <a
            key={t.id}
            href={t.href}
            aria-current={active === t.id ? "page" : undefined}
            className="relative flex min-h-[58px] flex-1 flex-col items-center justify-center gap-1 text-[11px] leading-none font-medium text-muted-foreground outline-none focus-visible:bg-accent aria-[current=page]:font-semibold aria-[current=page]:text-brand-violet-deep dark:aria-[current=page]:text-brand-lilac"
          >
            <span className="relative">
              <t.icon aria-hidden="true" className="size-[22px]" strokeWidth={active === t.id ? 2.25 : 2} />
              {n > 0 ? (
                <span data-slot="nav-count" className="absolute -top-1.5 left-3.5 grid h-[18px] min-w-[18px] place-items-center rounded-full bg-destructive px-1 text-[11px] leading-none font-semibold text-white dark:bg-[#c4314b]">{n}</span>
              ) : null}
            </span>
            {t.label}
          </a>
        );
      })}
    </nav>
  );
}
