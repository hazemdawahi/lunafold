import { FileText } from "lucide-react";
import { parentOf } from "../../files/paths.ts";
import { openInApp } from "../../files/records.ts";
import { relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { forgetOpenInApp } from "../files/OpenInApp.tsx";
import { useAsync } from "../useAsync.ts";
import { href } from "../router.ts";
import { Loaded } from "../shared/Loaded.tsx";
import { QUIET_TEXT, Rack, RackRow, SkeletonRack, WordButton } from "../shared/Rack.tsx";
import { Section } from "../shared/Section.tsx";

/** The files that were opened in another app from this browser, until their edited versions are back. */
export function OpenedInApps() {
  const res = useAsync(() => openInApp.list(), []);
  const list = res.data ?? [];
  return (
    <Section title="Opened in other apps" slot="opened-in-apps">
      <Loaded loading={res.loading && !res.data} skeleton={<SkeletonRack rows={1} className="-my-1" />}>
        {list.length === 0 ? (
          <p data-slot="hint" className={QUIET_TEXT}>
            Files you open in another app show up here until you replace them.
          </p>
        ) : (
          <Rack label="Opened in other apps" className="-my-1">
            {list.map((r) => (
              <RackRow
                key={`${r.namespace}:${r.path}`}
                slot="list-row"
                part={`${r.namespace}:${r.path}`}
                icon={FileText}
                name={<RemoteText text={r.name} />}
                href={href(["file", r.namespace], { path: r.path })}
                line={
                  <span className="block truncate">
                    Opened {relativeTime(r.openedAt)}
                    {parentOf(r.path) ? (
                      <>
                        , in <RemoteText text={parentOf(r.path)} />
                      </>
                    ) : null}
                  </span>
                }
                action={
                  <WordButton label={`Forget ${r.name}`} onClick={() => forgetOpenInApp(r).then(res.reload)}>
                    Forget
                  </WordButton>
                }
              />
            ))}
          </Rack>
        )}
      </Loaded>
    </Section>
  );
}
