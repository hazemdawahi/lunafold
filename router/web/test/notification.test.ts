import { describe, expect, it } from "vitest";
import device from "../../../contracts/examples/push/PushMessage.device.json";
import permission from "../../../contracts/examples/push/PushMessage.permission.json";
import { shownFor } from "../src/sw/notification.ts";

// What the service worker shows for a push (push.md §5, §8). e2e/push.spec.ts has the worker itself.

const HUB = "https://lunafold-k3x9q2.sam.workers.dev";
const shown = (change: Record<string, unknown> = {}) => shownFor(JSON.stringify({ ...permission, notification: { ...permission.notification, ...change } }), HUB);
const path = (navigate: unknown) => shown({ navigate }).options.data.path;

describe("shownFor", () => {
  it("shows the router's words, and rings again for a newer one of the same session", () => {
    expect(shown()).toEqual({
      title: "shop on build-box",
      options: {
        body: "Claude asks before it runs a command.",
        icon: "/icons/icon-192.png",
        data: { path: "/#/s/5c8e2f1a-9b3d-4e7f-a6c2-0d1e4b8f9a73" },
        tag: permission.notification.tag,
        renotify: true,
      },
    });
    expect(shownFor(JSON.stringify(device), HUB).options.data.path).toBe("/approve#atr_01mb2k7q4r8s9t0v1w2x3y4z5c");
  });

  it("never leads to another site", () => {
    for (const address of ["https://evil.example/#/", `${HUB}.evil.example/`, "//evil.example/", "javascript:alert(1)", "https://", 7, undefined]) expect(path(address)).toBe("/#/");
    expect(path("/#/s/abc")).toBe("/#/s/abc");
  });

  it("nor by a path of its own origin that reads as another site's address", () => {
    for (const address of [`${HUB}//evil.example/x`, `${HUB}/\\evil.example/x`, `${HUB}///evil.example/#/`, "/\\evil.example/x"]) expect(path(address)).toBe("/#/");
    // What it shows opens on this origin, whatever resolves it.
    for (const address of ["/#/s/abc", `${HUB}/approve#atr_1`, "/a//b?c=//d#//e"]) expect(new URL(path(address), HUB).origin).toBe(HUB);
    expect(path("/a//b?c=//d#//e")).toBe("/a//b?c=//d#//e");
  });

  it("asks for no second ring without a tag, which a browser would refuse", () => {
    for (const tag of [undefined, "", 7]) expect(shown({ tag }).options).not.toHaveProperty("renotify");
  });

  it("shows something for a push it cannot read: Safari takes the permission back otherwise", () => {
    const plain = { title: "Lunafold", options: { body: "Open the app to see what is new.", icon: "/icons/icon-192.png", data: { path: "/#/" } } };
    for (const text of ["", "hello", "null", "[]", "{}", '{"web_push":8030,"notification":{"title":7}}']) expect(shownFor(text, HUB)).toEqual(plain);
  });
});
