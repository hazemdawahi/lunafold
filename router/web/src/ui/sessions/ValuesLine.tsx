import { useState, type ReactNode } from "react";
import type { AgentKind, TrustCard, TrustCardValues } from "../../contract.ts";
import type { ValuesFile } from "../../../../../contracts/ts/src/values.ts";
import { isApiError } from "../../api/errors.ts";
import { valuesApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { useMachines } from "../../state/machines.ts";
import { useProjects } from "../../state/projects.ts";
import { trustText, valuesOf, valuesText } from "../../state/trustCard.ts";
import { filesOf, valuesProjectName } from "../../state/values.ts";
import { Checkbox, reportError } from "../kit.tsx";
import { answerLook } from "../shared/Ask.tsx";
import { UnlockButton } from "../shared/UnlockButton.tsx";
import { useValuesYes, ValueNames, YesButton, YesNotes } from "../shared/ValuesYes.tsx";
import { TRUST_REASON, TrustButton } from "./TrustButton.tsx";
import { cn } from "@/lib/utils";

export interface TrustAskProps {
  card: TrustCard;
  agent?: AgentKind;
  trust: (listedAt: number) => Promise<unknown>;
  /** The hub holds another list, or none any more: another screen was first. */
  reload: () => Promise<unknown> | void;
  disabled?: boolean;
  /** The look of the words, where they are not the second line of a card. */
  look?: string;
  /** Where the words stand and where the answers do is each screen's own. */
  children: (parts: { words: ReactNode; answers: ReactNode }) => ReactNode;
}

/**
 * The words and the answers of a folder's question, wherever it is asked (files-api.md §10.3). On a server the project's
 * values are part of it (values.md §5.6): "Start" gives them and trusts the folder with one prompt of the passkey.
 */
export function TrustAsk(props: TrustAskProps) {
  const values = valuesOf(props.card);
  if (values) return <WithValues {...props} values={values} />;
  const { card, agent, trust, reload, disabled, look, children } = props;
  return children({ words: <Commands text={trustText(card, agent)} look={look} />, answers: <TrustButton {...answerLook("main")} disabled={disabled} card={card} trust={trust} reload={reload} /> });
}

const LINE = "text-pretty [overflow-wrap:anywhere]";
const SECOND = "mt-1.5 type-quiet";

/** What the folder can run is never cut: it is what the owner says yes to. */
function Commands({ text, look = SECOND }: { text: string; look?: string }) {
  return (
    <p role="status" className={cn(LINE, look)}>
      <RemoteText text={text} />
    </p>
  );
}

function WithValues({ card, agent, trust, reload, disabled, look = SECOND, children, values }: TrustAskProps & { values: TrustCardValues }) {
  const projects = useProjects();
  const machines = useMachines();
  const [everywhere, setEverywhere] = useState(false);
  const project = { spaceId: card.spaceId, root: values.root };
  const yes = useValuesYes(project, values.deviceId, everywhere);
  const name = valuesProjectName(project, projects);
  const said = valuesText(values, name, machines.find((m) => m.id === values.deviceId)?.name ?? "this server", agent);
  const commands = trustText(card, agent, name);
  const start = async () => {
    try {
      await withStepUp(() => trust(card.listedAt), { reason: TRUST_REASON });
    } catch (e) {
      if (!isApiError(e, "invalid_state")) throw e;
      await reload();
    }
  };
  return children({
    words: (
      <div data-slot="values-line">
        <Values said={said} project={project} look={look} />
        {commands ? <Commands text={commands} look={cn(look, "mt-1.5")} /> : null}
        <YesNotes yes={yes} />
        {yes.given ? null : (
          <Checkbox className="mt-1.5" checked={everywhere} disabled={disabled} onChange={(e) => setEverywhere(e.currentTarget.checked)}>
            On all my machines
          </Checkbox>
        )}
      </div>
    ),
    answers: (
      <>
        <YesButton {...answerLook("main")} verb="Start" yes={yes} then={start} disabled={disabled} />
        {/* A yes that stands sends them: from then on there is no start without them. */}
        {yes.given ? null : (
          <UnlockButton {...answerLook()} disabled={disabled} reason={TRUST_REASON} run={start}>
            {/* Under a line of commands "them" would be those, and they are trusted either way. */}
            {commands ? "Start without the values" : "Start without them"}
          </UnlockButton>
        )}
      </>
    ),
  });
}

/** "shop gets the 6 values from its .env files.": a tap on the count shows the names, which the page asks for only then. */
function Values({ said, project, look }: { said: ReturnType<typeof valuesText>; project: { spaceId: string; root: string }; look: string }) {
  const [files, setFiles] = useState<ValuesFile[] | null>(null);
  const [open, setOpen] = useState(false);
  const show = async () => {
    setOpen(!open);
    if (open || files) return;
    try {
      setFiles(filesOf(await valuesApi.view(), project));
    } catch (e) {
      setOpen(false);
      reportError(e);
    }
  };
  return (
    <>
      <p role="status" className={cn(LINE, look)}>
        <RemoteText text={said.before} />{" "}
        <button
          type="button"
          aria-expanded={open}
          onClick={() => void show()}
          className={cn("relative rounded-sm font-semibold underline underline-offset-[3px] outline-none", "after:absolute after:-inset-x-2 after:-inset-y-3 focus-visible:ring-[3px] focus-visible:ring-ring/60")}
        >
          {said.count}
        </button>{" "}
        <RemoteText text={said.after} />
      </p>
      {open && files ? (
        <div className="mt-2">
          <ValueNames files={files} />
        </div>
      ) : null}
    </>
  );
}
