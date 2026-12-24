import { ChevronLeft } from "lucide-react";
import { RemoteText } from "../../render/remoteText.tsx";
import { app } from "../../state/app.ts";
import { projectOf, useProjects } from "../../state/projects.ts";
import { sessionTitle } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";
import { BackLink } from "../shared/BackLink.tsx";
import { SkeletonChat } from "../shared/Skeletons.tsx";
import "../../look.css";
import { Skeleton } from "@/components/ui/skeleton";

/**
 * A session while its code is on its way: the head with what the page knows already, a conversation's shape and an empty
 * prompt box, each where it will be (session.css), so that nothing moves when the screen itself comes. It is in the
 * first download: it uses nothing that the first screen has not.
 */
export function SessionWaiting({ sessionId }: { sessionId: string }) {
  const session = useStore(app, (s) => s.sessions[sessionId]);
  const projects = useProjects();
  const project = session ? projectOf(session, projects) : null;
  return (
    <div data-slot="screen-waiting" className="@container/page flex min-h-0 min-w-0 flex-1 flex-col">
      <header
        data-slot="screen-header"
        className="grid shrink-0 grid-cols-[44px_minmax(0,1fr)_44px] items-center pt-[calc(env(safe-area-inset-top)+8px)] pr-[calc(var(--edge-right)+10px)] pl-[calc(var(--edge-left)+10px)] @[40rem]/page:mx-auto @[40rem]/page:w-[min(760px,100%-2*var(--gutter)-var(--edge-left)-var(--edge-right))] @[40rem]/page:grid-cols-[minmax(0,1fr)_auto_44px] @[40rem]/page:px-0 @[40rem]/page:pt-[calc(env(safe-area-inset-top)+16px)] @[40rem]/page:pb-3"
      >
        <BackLink href="#/" className="grid size-11 place-items-center rounded-full outline-none press focus-visible:ring-[3px] focus-visible:ring-ring/60 md:hidden">
          <ChevronLeft aria-hidden="true" className="size-5" strokeWidth={1.8} />
        </BackLink>
        <div className="col-start-2 row-start-1 min-h-[42px] min-w-0 content-center text-center @[40rem]/page:col-start-1 @[40rem]/page:pr-5 @[40rem]/page:text-left">
          <h1 tabIndex={-1} className="truncate text-[17px] leading-6 font-semibold outline-none">
            {session ? <RemoteText text={sessionTitle(session)} /> : <Skeleton className="mx-auto my-1 h-4 w-44 rounded-full @[40rem]/page:mx-0" />}
          </h1>
          {project ? (
            <p className="truncate text-[13px] leading-[18px] text-muted-foreground">
              <RemoteText text={project.name} />
            </p>
          ) : null}
        </div>
        <div aria-hidden="true" className="col-span-full mx-1.5 mt-2 h-14 rounded-2xl bg-(--bar) shadow-[inset_0_0_0_1px_var(--border)] @[40rem]/page:col-span-1 @[40rem]/page:col-start-2 @[40rem]/page:row-start-1 @[40rem]/page:mx-0 @[40rem]/page:mt-0 @[40rem]/page:mr-1 @[40rem]/page:w-60" />
      </header>
      <div className="mx-auto min-h-0 w-[min(760px,100%-40px-var(--edge-left)-var(--edge-right))] flex-1 overflow-hidden pt-[26px] @[40rem]/page:w-[min(760px,100%-2*var(--gutter)-var(--edge-left)-var(--edge-right))]">
        <SkeletonChat />
      </div>
      <div className="mx-auto w-[min(760px,100%-32px-var(--edge-left)-var(--edge-right))] shrink-0 pb-[max(12px,env(safe-area-inset-bottom))] @[40rem]/page:w-[min(760px,100%-2*var(--gutter)-var(--edge-left)-var(--edge-right))] @[40rem]/page:pb-[max(20px,env(safe-area-inset-bottom))]">
        <div aria-hidden="true" className="h-[98px] rounded-(--radius-panel) bg-card shadow-(--edge)" />
      </div>
    </div>
  );
}
