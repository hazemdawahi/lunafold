import { WORKSPACE } from "../../state/words.ts";
import { buttonClass } from "../kit.tsx";
import { EmptyState } from "../shared/EmptyState.tsx";
import { Page } from "../shared/Page.tsx";

/** An address without a session: it was deleted, here or on another device. A download of its own, as few ever see it. */
export function Gone() {
  return (
    <Page slot="session-gone" title="Session" backHref="#/">
      <EmptyState
        whole
        title="This session is gone."
        hint="It was deleted, here or on another device."
        action={
          <a href="#/" className={buttonClass({ variant: "outline" })}>
            {WORKSPACE}
          </a>
        }
      />
    </Page>
  );
}
