import { describe, expect, it } from "vitest";
import type { AppPassword, Passkey, WebSession } from "../src/contract.ts";
import { browserLabel, deviceKind } from "../src/ui/more/userAgent.ts";
import { appsInShort, browsersInShort, dayWords, namesInShort, ownFirst, passkeysInShort, timeWords, usedWords } from "../src/ui/more/words.ts";

// The words of Settings (src/ui/more/words.ts), and what a browser's own description of itself is read as.

const NOW = new Date(2026, 11, 21, 19, 0).getTime();
const DAY = 86_400_000;

describe("times on a row", () => {
  it("are a day, with its year only where it is another one, and no time", () => {
    expect(dayWords(new Date(2026, 11, 2, 9, 15).getTime(), NOW, "en-US")).toBe("Dec 2");
    expect(dayWords(new Date(2025, 10, 30).getTime(), NOW, "en-US")).toBe("Nov 30, 2025");
  });

  it("are the time alone for what ends soon, and it stays with its AM or PM", () => {
    const at = new Date(2026, 11, 21, 18, 5).getTime();
    expect(timeWords(at, "en-US")).toBe(`6:05${String.fromCharCode(160)}PM`);
    expect(timeWords(at, "en-GB")).toBe("18:05");
  });

  it("say how long ago something was used, and the day once that is long ago", () => {
    expect(usedWords(NOW, NOW)).toBe("Used just now");
    expect(usedWords(NOW - 4 * DAY, NOW)).toBe("Used 4 d ago");
    expect(usedWords(new Date(2026, 9, 3).getTime(), NOW, "en-US")).toBe("Used Oct 3");
    expect(usedWords(null, NOW)).toBe("Not used yet");
  });
});

describe("what stands beside a page of Settings", () => {
  const passkeys = ["iPhone", "Studio MacBook", "iPad"].map((name, i) => ({ passkeyId: `pk_${i}`, name }) as unknown as Passkey);

  it("names two, and counts the others", () => {
    expect([namesInShort([]), namesInShort(["iPhone"]), namesInShort(["iPhone", "iPad"]), namesInShort(["iPhone", "iPad", "Mac"])]).toEqual(["", "iPhone", "iPhone and iPad", "iPhone and 2 more"]);
  });

  it("starts with the passkey of this browser", () => {
    expect(passkeysInShort(passkeys.slice(0, 2), "pk_1")).toBe("Studio MacBook and iPhone");
    expect(passkeysInShort(passkeys, "pk_2")).toBe("iPad and 2 more");
    expect(passkeysInShort([], null)).toBe("None");
    expect(ownFirst(["a", "b", "c"], (x) => x === "c")).toEqual(["c", "a", "b"]);
  });

  it("counts the browsers, and names the app passwords", () => {
    const browser = (current: boolean) => ({ current }) as WebSession;
    expect(browsersInShort([browser(true)])).toBe("Only this one");
    expect(browsersInShort([browser(false), browser(true), browser(false)])).toBe("This one and 2 more");
    expect(appsInShort([])).toBe("None yet");
    expect(appsInShort([{ name: "Finder on Mac mini" } as AppPassword])).toBe("Finder on Mac mini");
  });
});

describe("a browser's own description of itself", () => {
  const UA = {
    iphone: "Mozilla/5.0 (iPhone; CPU iPhone OS 27_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.0 Mobile/15E148 Safari/604.1",
    pixel: "Mozilla/5.0 (Linux; Android 17; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36",
    tablet: "Mozilla/5.0 (Linux; Android 17; Pixel Tablet) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36",
    mac: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.0 Safari/605.1.15",
    windows: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36 Edg/143.0.0.0",
  };

  it("has a short name and the kind of its device", () => {
    expect(Object.values(UA).map((ua) => [browserLabel(ua), deviceKind(ua)])).toEqual([
      ["Safari on iPhone", "phone"],
      ["Chrome on Android", "phone"],
      ["Chrome on Android", "tablet"],
      ["Safari on Mac", "computer"],
      ["Edge on Windows", "computer"],
    ]);
  });

  it("stays unknown where it says nothing", () => {
    expect([browserLabel("curl/8.0"), deviceKind("curl/8.0"), browserLabel(null), deviceKind(undefined)]).toEqual([null, null, null, null]);
  });
});
