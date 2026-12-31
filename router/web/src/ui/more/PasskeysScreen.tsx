import { useEffect, useMemo, useState } from "react";
import { Fingerprint, Pencil, Plus, Share2 } from "lucide-react";
import type { Passkey, SetupCodeResponse } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { authApi } from "../../api/routes.ts";
import { createRegistration, guessPasskeyName, PasskeyCancelled } from "../../auth/passkeys.ts";
import { stepUpFresh, withStepUp } from "../../auth/stepUp.ts";
import { unlockName } from "../../auth/unlock.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { useKept } from "../../state/kept.ts";
import { optimistic } from "../../state/optimistic.ts";
import { useStore } from "../../state/store.ts";
import { useNow } from "../hooks.ts";
import { ActionButton, Button, Field, Input, Modal, ModalActions, useModalClose } from "../kit.tsx";
import { Question, UnlockQuestion, useQuestions } from "../machines/questions.ts";
import { PARTS, SLOW } from "../machines/waiting.tsx";
import { Sentence, SlowLine } from "../shared/Lines.tsx";
import { Loaded } from "../shared/Loaded.tsx";
import { Failed, FOCUS, Page } from "../shared/Page.tsx";
import { QUIET_TEXT, Rack, RackRow, SkeletonRack, UnderRows, useRowPage, WordButton } from "../shared/Rack.tsx";
import { Section } from "../shared/Section.tsx";
import { UnlockButton } from "../shared/UnlockButton.tsx";
import { CopyLine } from "./CopyLine.tsx";
import { RowWords } from "./RowWords.tsx";
import { PasskeysLead } from "./waiting.tsx";
import { dayWords, ownFirst, timeWords, usedWords } from "./words.ts";
import { cn } from "@/lib/utils";

// Passkeys (auth.md §2, §4.4): adding one with an existing session and deleting one need a step-up; the last one
// needs `force=1`.

const NAME_MAX = 64;

/** Two taps, each with a prompt of its own: Safari runs a passkey only close to its tap. */
function AddPasskeySheet({ onDone, onClose }: { onDone(): void; onClose(): void }) {
  const [ready, setReady] = useState(stepUpFresh());
  const [name, setName] = useState(guessPasskeyName());
  const registration = useMemo(() => createRegistration(null), []);
  useEffect(() => {
    if (ready) registration.warm();
  }, [ready, registration]);
  const add = async () => {
    try {
      await registration.run(name.trim());
      toast("Passkey added.", "success");
      onDone();
    } catch (e) {
      if (e instanceof PasskeyCancelled) return;
      // The step-up expired between the two taps: ask for it again instead of failing on every retry.
      if (isApiError(e, "step_up_required")) setReady(false);
      else registration.warm();
      throw e;
    }
  };
  return (
    <Modal title="Add a passkey" description={ready ? `Your device asks for ${unlockName()} and makes it.` : "First the passkey that you have, then the new one."} onClose={onClose}>
      {ready ? (
        <>
          <Field label="Name">
            <Input value={name} maxLength={NAME_MAX} onChange={(e) => setName(e.currentTarget.value)} />
          </Field>
          <ModalActions>
            <ActionButton variant="default" onClick={add} disabled={!name.trim()}>
              Create passkey
            </ActionButton>
          </ModalActions>
        </>
      ) : (
        <ModalActions className="mt-1">
          <UnlockButton reason="Add a passkey" run={async () => setReady(true)} />
        </ModalActions>
      )}
    </Modal>
  );
}

function RenameForm({ p, onName }: { p: Passkey; onName(name: string): void }) {
  const close = useModalClose();
  const [name, setName] = useState(p.name);
  const clean = name.trim();
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        if (clean !== p.name) onName(clean);
        close();
      }}
    >
      <Field label="Name">
        <Input value={name} maxLength={NAME_MAX} onChange={(e) => setName(e.currentTarget.value)} />
      </Field>
      <ModalActions>
        <Button type="submit" disabled={!clean}>
          Save
        </Button>
      </ModalActions>
    </form>
  );
}

/** A setup code (auth.md §3) for a device with no session: single use, shown only here. */
function SetupLinkSheet({ res, onClose }: { res: SetupCodeResponse; onClose(): void }) {
  return (
    <Modal
      title="Setup link"
      description={`Open it on the other phone or computer before ${timeWords(res.expiresAt)}. It adds a passkey there, works once and is shown only now.`}
      onClose={onClose}
    >
      <CopyLine label="Setup link" what="Link" text={res.url} cut className="mt-1" />
      <ModalActions>
        <Button onClick={onClose}>Done</Button>
        {"share" in navigator ? (
          <Button variant="outline" onClick={() => void navigator.share({ url: res.url }).catch(() => undefined)}>
            <Share2 aria-hidden="true" className="size-4" />
            Share
          </Button>
        ) : null}
      </ModalActions>
    </Modal>
  );
}

/**
 * Deleting one, and the second question when it is the last: without a passkey only the computer lets its owner back in.
 * `knownAlone`: machines that joined before the other passkeys know only this one, so with it gone they take no yes to
 * Auto mode and Bypass permissions until a recovery (auth.md §4.5).
 */
function DeletePasskey({ p, current, knownAlone, onDone, onClose }: { p: Passkey; current: boolean; knownAlone: boolean; onDone(): void; onClose(): void }) {
  const [last, setLast] = useState(false);
  const deleted = () => {
    toast("Passkey deleted.", "success");
    onDone();
  };
  if (last) {
    return (
      <Question
        title="This is your last passkey"
        onClose={onClose}
        action={
          <ActionButton
            variant="danger"
            onClick={async () => {
              await withStepUp(() => authApi.deletePasskey(p.passkeyId, true), { reason: "Delete your last passkey" });
              deleted();
            }}
          >
            Delete my last passkey
          </ActionButton>
        }
      >
        <Sentence text={`Without one you get back in only from your computer, with \`npx lunafold init --recover\`. That signs out every machine${app.get().status?.awake?.includes("file_apps") ? ", browser and file app" : " and browser"}.`} />
      </Question>
    );
  }
  return (
    <UnlockQuestion
      title={`Delete “${escapeRemote(p.name)}”?`}
      verb="Delete"
      reason="Delete a passkey"
      onClose={onClose}
      run={async () => {
        try {
          await authApi.deletePasskey(p.passkeyId, false);
        } catch (e) {
          if (!isApiError(e, "invalid_state")) throw e;
          return setLast(true);
        }
        deleted();
      }}
    >
      <p>{current ? "You signed in with this passkey: this browser is signed out." : "The browsers that signed in with it are signed out."}</p>
      {knownAlone ? <p>Some of your machines may know only this one for Auto mode and Bypass permissions: use one of those modes once before you delete it.</p> : null}
    </UnlockQuestion>
  );
}

function RenameButton({ p, onOpen }: { p: Passkey; onOpen(): void }) {
  return (
    // 44 px to a finger, without making the line higher.
    <button type="button" aria-label={`Rename ${escapeRemote(p.name)}`} onClick={onOpen} className={cn(FOCUS, "relative -my-1 -ml-1.5 grid size-7 place-items-center rounded-full text-muted-foreground after:absolute after:-inset-2 press hover:bg-accent hover:text-foreground")}>
      <Pencil aria-hidden="true" className="size-[15px]" />
    </button>
  );
}

export function PasskeysScreen() {
  const me = useStore(app, (s) => s.me);
  const yes = useStore(app, (s) => s.status?.ownerYes);
  const res = useKept("passkeys", () => authApi.passkeys());
  const now = useNow();
  const [adding, setAdding] = useState(false);
  const [renaming, setRenaming] = useState<Passkey | null>(null);
  const [deleting, setDeleting] = useState<Passkey | null>(null);
  const [setupLink, setSetupLink] = useState<SetupCodeResponse | null>(null);
  useRowPage("#/settings/passkeys");
  useQuestions();
  const isOwn = (p: Passkey) => p.passkeyId === me?.passkeyId;
  const knownAlone = (p: Passkey) => !yes && !!list && list.length > 1 && list.every((x) => x.createdAt >= p.createdAt);
  const list = res.data ? ownFirst(res.data.passkeys, isOwn) : null;
  // How long the list is, nobody knows before it is there: what stands under it comes with it, and never moves.
  const settled = list !== null || !!res.error;
  /** The name changes in the list at once, and is put back when the hub does not take it. */
  const rename = (p: Passkey, name: string) => {
    const named = (as: string) => list && res.setData({ passkeys: list.map((x) => (x.passkeyId === p.passkeyId ? { ...x, name: as } : x)) });
    void optimistic(
      () => {
        named(name);
        return () => void named(p.name);
      },
      () => authApi.renamePasskey(p.passkeyId, name),
      "Not renamed.",
    );
  };
  return (
    <Page slot="passkeys-screen" title="Passkeys" backHref="#/settings" className={PARTS}>
      <PasskeysLead />
      <div className="flex flex-col gap-4">
        <Loaded loading={!settled} skeleton={<SkeletonRack rows={2} dated />} className={PARTS}>
          <div className="flex flex-col gap-4">
            <Failed error={res.error} onRetry={res.reload} />
            {list ? (
              <Rack label="Passkeys">
                {list.map((p) => (
                  <RackRow
                    key={p.passkeyId}
                    slot="list-row"
                    part={p.passkeyId}
                    icon={Fingerprint}
                    name={<RemoteText text={p.name} />}
                    beside={<RenameButton p={p} onOpen={() => setRenaming(p)} />}
                    line={<RowWords more={`added ${dayWords(p.createdAt, now)}`}>{isOwn(p) ? "This browser" : usedWords(p.lastUsedAt, now)}</RowWords>}
                    action={
                      <WordButton label={`Delete ${escapeRemote(p.name)}`} onClick={() => setDeleting(p)}>
                        Delete
                      </WordButton>
                    }
                  />
                ))}
              </Rack>
            ) : null}
            <UnderRows className="flex flex-col">
              <Button className="sm:self-start" onClick={() => setAdding(true)}>
                <Plus aria-hidden="true" className="size-[18px]" />
                Add a passkey
              </Button>
            </UnderRows>
          </div>
          <UnderRows>
            <Section title="Another phone or computer" className="gap-3">
              <p className={QUIET_TEXT}>Get a link that adds a passkey there. It works once.</p>
              <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:gap-4">
                <UnlockButton variant="outline" reason="Add a passkey on another device" run={async () => setSetupLink(await authApi.createSetupCode())}>
                  Get a setup link
                </UnlockButton>
                <p className={cn(QUIET_TEXT, "max-sm:text-center")}>Asks for {unlockName()}.</p>
              </div>
            </Section>
          </UnderRows>
        </Loaded>
        <SlowLine active={!settled} className={SLOW} />
      </div>
      {setupLink ? (
        <SetupLinkSheet
          res={setupLink}
          onClose={() => {
            setSetupLink(null);
            res.reload();
          }}
        />
      ) : null}
      {adding ? (
        <AddPasskeySheet
          onClose={() => setAdding(false)}
          onDone={() => {
            setAdding(false);
            res.reload();
          }}
        />
      ) : null}
      {renaming ? (
        <Modal title="Rename passkey" onClose={() => setRenaming(null)}>
          <RenameForm p={renaming} onName={(name) => rename(renaming, name)} />
        </Modal>
      ) : null}
      {deleting ? (
        <DeletePasskey
          p={deleting}
          current={isOwn(deleting)}
          knownAlone={knownAlone(deleting)}
          onClose={() => setDeleting(null)}
          onDone={() => {
            setDeleting(null);
            // Its row goes with the word that says so, not with the hub's next list.
            if (list) res.setData({ passkeys: list.filter((x) => x.passkeyId !== deleting.passkeyId) });
            res.reload();
          }}
        />
      ) : null}
    </Page>
  );
}
