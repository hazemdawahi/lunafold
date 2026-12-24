// @vitest-environment happy-dom
import { describe, expect, it } from "vitest";
import appIcon from "../../../docs/brand/lunafold-app-icon.svg?raw";
import logo from "../../../docs/brand/lunafold-logo-dark.svg?raw";
import mark from "../../../docs/brand/lunafold-mark.svg?raw";
import page from "../index.html?raw";
import icon from "../public/icons/icon.svg?raw";
import manifest from "../public/manifest.webmanifest?raw";
import { Logo } from "../src/ui/kit.tsx";
import { Light, MoonLine } from "../src/ui/shared/Ground.tsx";
import { Wordmark } from "../src/ui/shared/Wordmark.tsx";
import { render } from "./helpers/render.ts";

// The page's icon and in-app logo are the brand's (docs/brand): the same artwork as the README and the app icons.

const brandPaths = (svg: string) => [...svg.matchAll(/<path fill="(#[0-9a-f]{6})" d="([^"]+)"\/>/g)].map((m) => [m[1], m[2]]);

describe("brand", () => {
  it("the in-app Logo draws the mark's five paths in its 64×64 box", () => {
    const el = document.createElement("div");
    render(<Logo />, el);
    const drawn = [...el.querySelectorAll("svg > *")].map((p) => [p.getAttribute("fill"), p.getAttribute("d")]);
    expect(drawn).toHaveLength(5);
    expect(drawn).toEqual(brandPaths(mark));
    expect(el.querySelector("svg")?.getAttribute("viewBox")).toBe("0 0 64 64");
    render(null, el);
  });

  it("the name beside the logo has the strokes of the brand's", () => {
    const el = document.createElement("div");
    render(<Wordmark />, el);
    expect([...el.querySelectorAll("path")].map((p) => p.getAttribute("d"))).toEqual([...logo.matchAll(/<path stroke="#[0-9a-f]{6}" d="([^"]+)"/g)].map((m) => m[1]));
    render(null, el);
  });

  it("what index.html shows before any script runs is the app's own ground: its light, its moon, and its colour in the bar over the page", () => {
    const el = document.createElement("div");
    render(
      <>
        <Light />
        <MoonLine>My workspace</MoonLine>
      </>,
      el,
    );
    const first = new DOMParser().parseFromString(page, "text/html");
    const looks = (root: Element) => [".lf-light", ".lf-moon"].map((look) => root.querySelectorAll(look).length);
    expect(looks(first.querySelector("#opening")!)).toEqual([1, 1]);
    expect(looks(el)).toEqual([1, 1]);
    render(null, el);
    // e2e/shell.spec.ts holds these two against the ground of the page. The installed app opens on the dark one.
    const bar = (scheme: string) => first.querySelector(`meta[name="theme-color"][media="(prefers-color-scheme: ${scheme})"]`)?.getAttribute("content");
    expect([bar("light"), bar("dark")]).toEqual(["#fbf9fd", "#0b0818"]);
    expect(JSON.parse(manifest)).toMatchObject({ background_color: bar("dark"), theme_color: bar("dark") });
  });

  it("the app icon is the brand's, with the rounded background make-icons.mjs strips for the maskable icon", () => {
    expect(icon).toContain('<rect width="512" height="512" rx="112" fill="#1d1533"/>');
    expect(icon.replace(' rx="112"', "")).toBe(appIcon);
  });
});
