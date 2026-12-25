// One download: what stands in for a screen, for an open document and for New session while their code is on its way. It
// comes right behind the first picture (shell/screens.tsx). What stands in for a session is in the start-up bundle: a
// session is a first screen too.
export { NewSessionWaiting } from "../../sessions/NewSessionWaiting.tsx";
export {
  DocWaiting,
  EditorWaiting,
  FileWaiting,
  FolderWaiting,
  HubWaiting,
  MachinesWaiting,
  MachineWaiting,
  ProjectsWaiting,
  ProjectWaiting,
  SettingsListWaiting,
  SettingsWaiting,
  ShareWaiting,
} from "../../shared/Waiting.tsx";
