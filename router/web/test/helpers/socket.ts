import { PING_FRAME, type SocketLike } from "../../src/api/viewer.ts";

// A WebSocket double: the test plays the router side.

export type Frame = Record<string, unknown> & { type: string; id?: string };

export class FakeSocket implements SocketLike {
  readyState = 0;
  readonly sent: string[] = [];
  closed: { code: number | undefined; reason: string | undefined } | null = null;
  onopen: ((ev: unknown) => void) | null = null;
  onmessage: ((ev: { data: unknown }) => void) | null = null;
  onclose: ((ev: { code: number; reason: string }) => void) | null = null;
  onerror: ((ev: unknown) => void) | null = null;

  constructor(
    readonly url: string,
    readonly protocols: string[],
  ) {}

  send(data: string): void {
    if (this.readyState !== 1) throw new Error("socket not open");
    this.sent.push(data);
  }

  /** Browsers deliver `close` asynchronously; the client must not wait for it. */
  close(code?: number, reason?: string): void {
    this.closed = { code, reason };
    this.readyState = 3;
  }

  open(): void {
    this.readyState = 1;
    this.onopen?.({});
  }

  receive(msg: unknown): void {
    this.onmessage?.({ data: typeof msg === "string" ? msg : JSON.stringify(msg) });
  }

  receiveRaw(data: unknown): void {
    this.onmessage?.({ data });
  }

  serverClose(code: number, reason = ""): void {
    this.readyState = 3;
    this.onclose?.({ code, reason });
  }

  /** Parsed frames other than heartbeats. */
  frames(): Frame[] {
    return this.sent.filter((s) => s !== PING_FRAME).map((s) => JSON.parse(s) as Frame);
  }

  framesOf(type: string): Frame[] {
    return this.frames().filter((f) => f.type === type);
  }

  lastOf(type: string): Frame {
    const list = this.framesOf(type);
    const f = list[list.length - 1];
    if (!f) throw new Error(`no ${type} frame sent`);
    return f;
  }

  pings(): number {
    return this.sent.filter((s) => s === PING_FRAME).length;
  }

  ack(frame: Frame, result?: unknown): void {
    this.receive({ v: 1, type: "ack", ts: 1, replyTo: frame.id, ...(result === undefined ? {} : { result }) });
  }

  error(frame: Frame, code: string, extra: Record<string, unknown> = {}): void {
    this.receive({ v: 1, type: "error", ts: 1, replyTo: frame.id, code, message: code, retryable: false, ...extra });
  }
}
