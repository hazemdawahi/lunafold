// The deployment's one SQLite-backed Durable Object (config.md §4): RPC entry points for the Worker, hibernatable
// WebSockets (stream.md) and the single alarm. All logic lives in App.
import { DurableObject } from "cloudflare:workers";
import type { Settings } from "../../../contracts/ts/src/index.ts";
import type { FilesPrincipal } from "../../../contracts/ts/src/files-service.ts";
import type { Env } from "../env.ts";
import { App } from "./app.ts";
import type { FilesCall } from "./files-rpc.ts";
import type { ApiCall, ApiReply, BlobWrite, FromWorker, Result, Uploader } from "./types.ts";

/** stream.md §2: answered by the runtime without waking the object. */
export const PING = '{"v":1,"type":"ping"}';
export const PONG = '{"v":1,"type":"pong"}';

export class Control extends DurableObject<Env> {
  private readonly app: App;

  constructor(ctx: DurableObjectState, env: Env) {
    super(ctx, env);
    this.app = new App(ctx, env);
    ctx.setWebSocketAutoResponse(new WebSocketRequestResponsePair(PING, PONG));
    void ctx.blockConcurrencyWhile(() => this.app.init());
  }

  api(call: ApiCall): Promise<ApiReply> {
    return this.app.api(call);
  }

  filesCall(call: FilesCall & FromWorker): Promise<Result<unknown>> {
    return this.app.filesRpc(call);
  }

  /** webdav.md §13: with a list of machines the file apps are asleep, since they sign nothing. */
  davSleeps(): Promise<Result<boolean>> {
    return this.app.rpc(() => this.app.trustList() !== null);
  }

  verifyAppPassword(hash: string | null, ip: string | null): Promise<Result<Extract<FilesPrincipal, { kind: "app_password" }> | null>> {
    return this.app.verifyAppPassword(hash, ip);
  }

  revokeExposedAppPassword(id: string): Promise<Result<null>> {
    return this.app.revokeExposedAppPassword(id);
  }

  blobsReported(up: Uploader | null, writes: BlobWrite[]): Promise<Result<string[]>> {
    return this.app.blobsReported(up, writes);
  }

  bucketRefused(): Promise<Result<void>> {
    return this.app.rpc((at) => this.app.maintenance.move.refused(at));
  }

  getSettings(): Promise<Result<Settings>> {
    return this.app.rpc(() => this.app.settings());
  }

  override fetch(request: Request): Promise<Response> {
    return this.app.upgrade(request);
  }

  override webSocketMessage(ws: WebSocket, message: string | ArrayBuffer): Promise<void> {
    return this.app.wsMessage(ws, message);
  }

  override webSocketClose(ws: WebSocket, code: number): Promise<void> {
    return this.app.wsClose(ws, code);
  }

  override webSocketError(ws: WebSocket): Promise<void> {
    return this.app.wsClose(ws, 1011);
  }

  override alarm(): Promise<void> {
    return this.app.alarm();
  }
}
