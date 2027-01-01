// The commands that a person types on a computer where this page only shows (state/list.ts). Apart from it, since the page starts
// without them.

/**
 * A name from outside as one word of a command that somebody pastes into a terminal: as it is, or between double quotes, which
 * every shell knows. Null for one that a shell would read more in, or a program as an option: it is never in a command. To
 * PowerShell the curly double quotes are quotes too.
 */
export function commandWord(name: string): string | null {
  if (name === "." || /^[A-Za-z0-9_][A-Za-z0-9._/-]*$/.test(name)) return name;
  return /^[^-"“”„'$\\!`%\p{C}][^"“”„'$\\!`%\p{C}]*$/u.test(name) ? `"${name}"` : null;
}

type Named = { id: string; name: string };
/** The commands take the id of a machine too. */
const machineWord = ({ id, name }: Named): string => commandWord(name) ?? id;

export const YES_COMMAND = "lunafold yes";
export const removeCommand = (m: Named): string => `lunafold remove ${machineWord(m)}`;
/**
 * `root`: the project's folder in the workspace, "" for the workspace itself. Without a project the command would be about all
 * of them, so one that cannot be typed is answered with the question that waits on the computer.
 */
export function allowValuesCommand(server: Named, root: string): string {
  const project = commandWord(root || ".");
  return project === null ? YES_COMMAND : `lunafold values allow ${machineWord(server)} ${project}`;
}
