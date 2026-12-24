// A short name for a signed-in browser, read from the User-Agent string the router keeps for each web session
// (auth.md §5): "Safari on iPhone". It is a reading aid only. The whole string is shown beside it, and a string this
// does not know gives null, so the screen shows the string itself.

/** The first match wins: every Chromium browser also says "Chrome" and "Safari", and Chrome says "Safari". */
const BROWSERS: Array<[RegExp, string]> = [
  [/\bEdg(?:e|A|iOS)?\/\d/, "Edge"],
  [/\b(?:OPR|OPT)\/\d|\bOpera\b/, "Opera"],
  [/\bSamsungBrowser\/\d/, "Samsung Internet"],
  [/\b(?:Firefox|FxiOS)\/\d/, "Firefox"],
  [/\b(?:Chrome|CriOS|Chromium)\/\d/, "Chrome"],
  [/\bVersion\/\d.*\bSafari\/\d/, "Safari"],
];

/** The first match wins: an iPhone also says "Mac OS X", and Android says "Linux". */
const SYSTEMS: Array<[RegExp, string]> = [
  [/\biPhone\b/, "iPhone"],
  [/\biPad\b/, "iPad"],
  [/\bAndroid\b/, "Android"],
  [/\bCrOS\b/, "ChromeOS"],
  [/\bWindows\b/, "Windows"],
  [/\bMacintosh\b|\bMac OS X\b/, "Mac"],
  [/\bLinux\b/, "Linux"],
];

/** What the browser runs on, for the mark of its row; null when the string does not say. An Android phone says "Mobile". */
const DEVICES: Array<[RegExp, "phone" | "tablet" | "computer"]> = [
  [/\biPhone\b|\bAndroid\b.*\bMobile\b/, "phone"],
  [/\biPad\b|\bAndroid\b/, "tablet"],
  [/\bMacintosh\b|\bWindows\b|\bCrOS\b|\bLinux\b/, "computer"],
];

const first = <T extends string>(ua: string, list: Array<[RegExp, T]>): T | null => list.find(([re]) => re.test(ua))?.[1] ?? null;

export const deviceKind = (userAgent: string | null | undefined) => first(userAgent ?? "", DEVICES);

/** "Chrome on Android", or only the browser or only the system when the other is unknown; null when both are. */
export function browserLabel(userAgent: string | null | undefined): string | null {
  const ua = userAgent ?? "";
  const browser = first(ua, BROWSERS);
  const system = first(ua, SYSTEMS);
  if (browser && system) return `${browser} on ${system}`;
  return browser ?? system;
}
