// @vitest-environment happy-dom
import { describe, expect, it } from "vitest";
import appIcon from "../../../docs/brand/lunafold-app-icon.svg?raw";
import mark from "../../../docs/brand/lunafold-mark.svg?raw";
import icon from "../public/icons/icon.svg?raw";
import { Logo } from "../src/ui/kit.tsx";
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

  it("the app icon is the brand's, with the rounded background make-icons.mjs strips for the maskable icon", () => {
    expect(icon).toContain('<rect width="512" height="512" rx="112" fill="#1d1533"/>');
    expect(icon.replace(' rx="112"', "")).toBe(appIcon);
  });
});
