import { createContext, useContext, useId, type ComponentProps, type ReactNode } from "react";
import { Check } from "lucide-react";
import { Input as BaseInput } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/native-select";
import { Textarea as BaseTextarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";

// Fields. A control inside a Field takes its label, its hint or error and its invalid state from it.

interface FieldLink {
  id: string;
  noteId: string | undefined;
  invalid: boolean;
}

const FieldContext = createContext<FieldLink | null>(null);

/** For a control of your own inside a Field: its id, what describes it and whether it is invalid. */
export function useField<P extends { id?: string | undefined; "aria-describedby"?: string | undefined; "aria-invalid"?: ComponentProps<"input">["aria-invalid"] }>(props: P): P {
  const field = useContext(FieldContext);
  if (!field) return props;
  return { ...props, id: props.id ?? field.id, "aria-describedby": props["aria-describedby"] ?? field.noteId, "aria-invalid": props["aria-invalid"] ?? (field.invalid || undefined) };
}

/** A labelled control with a hint under it; an `error` takes the hint's place and marks the control invalid. */
export function Field({ label, hint, error, className, children }: { label: ReactNode; hint?: ReactNode; error?: ReactNode; className?: string; children: ReactNode }) {
  const id = useId();
  const note = error || hint;
  const link: FieldLink = { id, noteId: note ? `${id}-note` : undefined, invalid: !!error };
  return (
    <div data-slot="field" className={cn("flex flex-col gap-1.5", className)}>
      <Label htmlFor={id} className="type-quiet font-medium">
        {label}
      </Label>
      <FieldContext.Provider value={link}>{children}</FieldContext.Provider>
      {note ? (
        <p id={link.noteId} data-slot={error ? "field-error" : "field-hint"} className={cn("type-quiet", error ? "text-destructive" : "text-muted-foreground")}>
          {note}
        </p>
      ) : null}
    </div>
  );
}

/** The app's size for a control: as high as a button, and 16 px text under 768 px, which keeps iOS from zooming in. */
const CONTROL_SIZE = "h-12 rounded-2xl px-4 md:h-11 md:text-[15px]";

export function Input({ className, ...props }: ComponentProps<"input">) {
  return <BaseInput className={cn(CONTROL_SIZE, className)} {...useField(props)} />;
}

export function Textarea({ className, ...props }: ComponentProps<"textarea">) {
  return <BaseTextarea className={cn("min-h-24 rounded-2xl px-4 py-3 md:text-[15px]", className)} {...useField(props)} />;
}

/** The browser's own select, which a phone shows as its picker. */
export function Select({ className, ...props }: Omit<ComponentProps<"select">, "size">) {
  return (
    <div data-slot="select-field" className="[&>[data-slot=native-select-wrapper]]:w-full">
      <NativeSelect className={cn(CONTROL_SIZE, "py-0 text-base", className)} {...useField(props)} />
    </div>
  );
}

/**
 * The box or the ring of one choice, as high as the first line beside it. The page draws it, over the browser's own:
 * that one is grey in the dark, and Safari shows no ring around it. Where the system sets the colours it draws its own.
 * The label around it brings the words, and shows the focus where all of it is the choice.
 */
export function Tick({ type, className, ...props }: Omit<ComponentProps<"input">, "type"> & { type: "checkbox" | "radio" }) {
  const box = type === "checkbox";
  return (
    <span className="relative grid h-(--type-row-line) w-[22px] shrink-0 place-content-center place-items-center">
      <input
        type={type}
        className={cn(
          "peer size-[22px] appearance-none border-[1.5px] border-foreground/45 bg-foreground/5 transition-[background-color,border-color] duration-(--motion-fast) outline-none checked:border-primary checked:bg-primary disabled:opacity-50 forced-colors:appearance-auto",
          box ? "rounded-[7px]" : "rounded-full",
          className,
        )}
        {...props}
      />
      {box ? (
        <Check aria-hidden="true" strokeWidth={3} className="pointer-events-none absolute size-3.5 text-primary-foreground opacity-0 peer-checked:opacity-100 forced-colors:hidden" />
      ) : (
        <span aria-hidden="true" className="pointer-events-none absolute size-2 rounded-full bg-primary-foreground opacity-0 peer-checked:opacity-100 forced-colors:hidden" />
      )}
    </span>
  );
}

/** A box to tick, with its words. */
export function Checkbox({ className, children, ...props }: Omit<ComponentProps<"input">, "type"> & { children: ReactNode }) {
  return (
    <label data-slot="checkbox-field" className={cn("flex min-h-11 items-center gap-3 type-row", className)}>
      <Tick type="checkbox" className="focus-visible:ring-[3px] focus-visible:ring-ring/60" {...props} />
      <span className="min-w-0">{children}</span>
    </label>
  );
}
