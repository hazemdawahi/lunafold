// The only place setup imports the contract package (by relative path, README §4).
export {
  DEFAULTS,
  FREE_PLAN_DEFAULTS,
  KEYCHAIN_SERVICE,
  MACHINE_IMAGE,
  NPM_PACKAGE,
  PROJECT_URL,
  TOKEN_PREFIXES,
  userAgent,
} from "../../contracts/ts/src/index.ts";
export type {
  Arch,
  BootstrapRequest,
  BootstrapResponse,
  CreateAppPasswordRequest,
  CreateAppPasswordResponse,
  CreateDeviceRequest,
  CreateEnrollmentCodeRequest,
  Device,
  DeviceTokenResponse,
  EnrollmentCodeResponse,
  ErrorResponse,
  LaptopConfig,
  LocalSpace,
  MachineEnrollment,
  MachineStatus,
  Os,
  Passkey,
  Plan,
  ProviderState,
  SetupCodeResponse,
  TokenResponse,
  WebSession,
} from "../../contracts/ts/src/index.ts";
export { AGENT_PROFILES } from "../../contracts/ts/src/agent-profiles.ts";
export { DEFAULT_SIZE, FLY_SIZES, MACHINE_IMAGE_REF, ProviderError, sameImage } from "../../contracts/ts/src/machine-provider.ts";
export type { MachineProvider, MachineProviderSetup, SetupMachine } from "../../contracts/ts/src/machine-provider.ts";
