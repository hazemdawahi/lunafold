// What each screen shows while its code is on its way (shell/part.tsx): its own top bar at once, with what the page
// knows already (a session's title from the row that was tapped, a file's name), and a skeleton of its shape under it.
// A screen uses the same shapes for its data, so its code and its data arrive as one. Each place has them beside its
// screens; here they are together, for the shell.

export { HubWaiting, MachinesWaiting, MachineWaiting } from "../machines/waiting.tsx";
export { SettingsListWaiting, SettingsWaiting } from "../more/waiting.tsx";
export { DocWaiting, EditorWaiting, FileWaiting, FolderWaiting, ProjectsWaiting, ProjectWaiting, ShareWaiting } from "../projects/waiting.tsx";
export { SessionWaiting } from "../sessions/waiting.tsx";
