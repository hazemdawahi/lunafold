// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { DataLine, DataView, Device } from "../src/contract.ts";
import { setFetch, setSleep } from "../src/api/http.ts";
import { app, onViewerMessage, onViewerState, signedOut } from "../src/state/app.ts";
import { bigNow, bring, keepBigFiles, useBigFiles, views, wasAsked } from "../src/state/bigFiles.ts";
import { BigPlace } from "../src/ui/files/BigFile.tsx";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { device, LAPTOP, NS, SERVER, serverDevice, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";

// The view of big files that a screen watches (src/state/bigFiles.ts), and a file's page (src/ui/files/BigFile.tsx).

const line = (more: Partial<DataLine> = {}): DataLine => ({ path: "train/last.pt", size: 12e9, on: [SERVER], coming: [], ...more });
const view = (...lines: DataLine[]): DataView => ({ spaceId: NS, lines });
const news = (spaceId = NS) => onViewerMessage({ v: 1, type: "data.view_changed", spaceId } as never);
const settle = async () => {
  for (let i = 0; i < 10; i++) await new Promise((r) => setTimeout(r, 0));
};

let root: HTMLElement;
let asked: string[];
let answer: () => Response | Promise<Response>;
beforeEach(() => {
  asked = [];
  answer = () => json(200, view(line()));
  setSleep(async () => undefined);
  setFetch(async (url, init) => {
    asked.push(`${init.method} ${url}`);
    return answer();
  });
  root = document.createElement("div");
  document.body.append(root);
});
afterEach(() => {
  render(null, root);
  root.remove();
  signedOut();
});

function Sizes({ ns = NS }: { ns?: string | null }) {
  const v = useBigFiles(ns);
  return <p>{v === undefined ? "waits" : v === null ? "none" : v.lines.map((l) => l.size).join()}</p>;
}

describe("the view of a linked folder", () => {
  it("is asked for once for all that show it, and again when the hub has news of that folder", async () => {
    render([<Sizes key="a" />, <Sizes key="b" />], root);
    expect(root.textContent).toBe("waitswaits");
    await settle();
    expect(root.textContent).toBe("1200000000012000000000");
    expect(asked).toEqual([`GET /v1/data?spaceId=${NS}`]);
    news("spc_other");
    await settle();
    expect(asked).toHaveLength(1);
    answer = () => json(200, view(line({ size: 5 })));
    news();
    await settle();
    expect(root.textContent).toBe("55");
  });

  it("is asked for once more when news come while an answer is on its way, however many", async () => {
    render(<Sizes />, root);
    await settle();
    let open: (r: Response) => void = () => undefined;
    answer = () => new Promise<Response>((r) => (open = r));
    for (let i = 0; i < 5; i++) news();
    await settle();
    expect(asked).toHaveLength(2);
    const first = open;
    answer = () => json(200, view(line({ size: 7 })));
    first(json(200, view(line({ size: 6 }))));
    await settle();
    expect(asked).toHaveLength(3);
    expect(root.textContent).toBe("7");
  });

  it("is nothing at an older hub, and at one that answers something else", async () => {
    answer = () => apiError(404, "not_found");
    render(<Sizes />, root);
    await settle();
    expect(root.textContent).toBe("none");
    // The hub is new after the connection was gone.
    answer = () => json(200, view(line()));
    onViewerState({ kind: "open" } as never);
    await settle();
    expect(root.textContent).toBe("12000000000");
    answer = () => json(200, {});
    news();
    await settle();
    expect(root.textContent).toBe("none");
  });

  it("stays as it was when the hub cannot be asked, and is asked for again when the connection is back", async () => {
    onViewerState({ kind: "open" } as never);
    render(<Sizes />, root);
    await settle();
    answer = () => apiError(500, "internal");
    news();
    await settle();
    expect(root.textContent).toBe("12000000000");
    answer = () => json(200, view(line({ size: 8 })));
    onViewerState({ kind: "waiting" } as never);
    onViewerState({ kind: "open" } as never);
    await settle();
    expect(root.textContent).toBe("8");
  });

  it("goes with the sign-out, and an answer that comes after it is nobody's", async () => {
    let open: (r: Response) => void = () => undefined;
    answer = () => new Promise<Response>((r) => (open = r));
    render(<Sizes />, root);
    await settle();
    signedOut();
    open(json(200, view(line())));
    await settle();
    expect(root.textContent).toBe("waits");
  });
});

describe("the hub's word of now, for a sentence that says that nothing is missing", () => {
  const now = () => {
    const v = bigNow(views.get(), NS);
    return v && typeof v === "object" ? v.lines.map((l) => l.size).join() : v;
  };
  const reconnect = () => {
    onViewerState({ kind: "waiting" } as never);
    onViewerState({ kind: "open" } as never);
  };
  const look = (visible: boolean) => {
    Object.defineProperty(document, "visibilityState", { configurable: true, get: () => (visible ? "visible" : "hidden") });
    document.dispatchEvent(new Event("visibilitychange"));
  };
  afterEach(() => look(true));

  it("tells a hub that has no big files from an answer that did not come", async () => {
    keepBigFiles([NS]);
    expect(now()).toBeUndefined();
    await settle();
    expect(now()).toBe("12000000000");
    const answers: Array<[() => Response, unknown]> = [
      [() => apiError(500, "internal"), "failed"],
      [() => apiError(404, "not_found"), null],
      [() => json(200, {}), "failed"],
      [() => apiError(501, "not_supported"), null],
      [() => { throw new TypeError("Failed to fetch"); }, "failed"],
      [() => json(200, view(line({ size: 5 }))), "5"],
    ];
    for (const [says, is] of answers) {
      answer = says;
      news();
      await settle();
      expect(now()).toBe(is);
    }
  });

  it("is on its way again when the connection was gone, and the answer to an earlier question is nobody's", async () => {
    onViewerState({ kind: "open" } as never);
    render(<Sizes />, root);
    await settle();
    let open: (r: Response) => void = () => undefined;
    answer = () => new Promise<Response>((r) => (open = r));
    news();
    await settle();
    const before = open;
    reconnect();
    await settle();
    expect([now(), root.textContent]).toEqual([undefined, "12000000000"]);
    before(json(200, view(line({ size: 1 }))));
    await settle();
    expect(now()).toBeUndefined();
    open(json(200, view(line({ size: 2 }))));
    await settle();
    expect([now(), root.textContent]).toEqual(["2", "2"]);
  });

  it("is on its way while there was news and nobody looked", async () => {
    keepBigFiles([NS]);
    await settle();
    look(false);
    answer = () => json(200, view(line({ size: 3 })));
    news();
    await settle();
    expect([asked.length, now()]).toEqual([1, undefined]);
    look(true);
    await settle();
    expect([asked.length, now()]).toEqual([2, "3"]);
  });

  it("is asked for once more when somebody looks again and the last answer did not come", async () => {
    answer = () => apiError(500, "internal");
    keepBigFiles([NS]);
    await settle();
    expect(now()).toBe("failed");
    answer = () => json(200, view(line({ size: 4 })));
    look(false);
    look(true);
    await settle();
    expect(now()).toBe("4");
    const before = asked.length;
    look(false);
    look(true);
    await settle();
    expect(asked).toHaveLength(before);
  });

  it("is kept until the sign-out, whatever shows, and asked for once", async () => {
    keepBigFiles([NS]);
    keepBigFiles([NS, "spc_other"]);
    await settle();
    expect(asked).toEqual([`GET /v1/data?spaceId=${NS}`, "GET /v1/data?spaceId=spc_other"]);
    // A screen that shows some of them came and went.
    render(<Sizes />, root);
    render(null, root);
    news();
    await settle();
    expect(asked).toHaveLength(3);
    signedOut();
    news();
    await settle();
    expect([asked.length, now()]).toEqual([3, undefined]);
    keepBigFiles([NS]);
    await settle();
    expect([asked.length, now()]).toEqual([4, "12000000000"]);
  });
});

describe("the page of a big file", () => {
  const knows = { capabilities: ["data"], presence: "online" } as Partial<Device>;
  beforeEach(() => app.set({ status: status({ devices: [device({ name: "MacBook", ...knows }), serverDevice(knows)] }) }));
  const button = () => root.querySelector("button");

  it("says where it is, and brings it with one tap", async () => {
    render(<BigPlace ns={NS} line={line()} />, root);
    expect(root.querySelector('[role="group"]')!.getAttribute("aria-label")).toBe("Where it is");
    expect(root.textContent).toBe("On build-boxBring to MacBook");
    answer = () => json(200, line({ coming: [{ to: LAPTOP, state: "moving", left: 12e9 }] }));
    button()!.click();
    await settle();
    expect(asked).toEqual(["POST /v1/data/bring"]);
    expect(wasAsked(NS, "train/last.pt", LAPTOP)).toBe(true);
    // It waits for room: asked once, it is not offered again.
    render(<BigPlace ns={NS} line={line({ coming: [{ to: LAPTOP, state: "waits", why: "no_room", left: 12e9 }] })} />, root);
    expect(root.textContent).toBe("On build-boxNot enough room on MacBook");
  });

  it("shows what the hub answers at once, and a name from outside with its hidden characters", async () => {
    render(<Sizes />, root);
    await settle();
    answer = () => json(200, line({ path: "train/new.pt", size: 1 }));
    await bring(NS, "train/new.pt", LAPTOP);
    await settle();
    expect(root.textContent).toBe("1,12000000000");
    app.set({ status: status({ devices: [device({ name: "Mac\u202eBook", ...knows }), serverDevice(knows)] }) });
    render(<BigPlace ns={NS} line={line({ on: [LAPTOP, SERVER] })} />, root);
    expect(root.textContent).toBe("On MacU+202EBook and build-box");
  });

  it("names the folder of a file inside, with its size", () => {
    render(<BigPlace ns={NS} line={line({ path: "train/data", size: 40e9, on: [LAPTOP] })} path="train/data/images/1.png" />, root);
    expect(root.textContent).toBe("It is in data/ (40 GB).On MacBook");  });
});
