// The page's build loads the class library's tables for its own classes alone (scripts/own-classes.ts). For each two of
// them the joined name has to be the one that the whole tables give, or a look would change in the built page only.
import { cn } from "cn";
import { createCn } from "cn/engine";
import { describe, expect, it } from "vitest";
import { ownClasses } from "../scripts/own-classes.ts";
import { texts } from "../scripts/own-numbers.ts";

const SRC = `${import.meta.dirname}/../src`;

describe("the class tables of the page's build", () => {
  it("join the page's own classes as the whole tables do", async () => {
    const source = await ownClasses(SRC);
    const { default: tables } = (await import(/* @vite-ignore */ `data:text/javascript,${encodeURIComponent(source)}`)) as { default: Parameters<typeof createCn>[0] };
    const own = createCn(tables);
    const words = [...new Set(texts(SRC).join("\n").match(/[^\s"'`{}<>;,]+/g))];
    // Of two equal names the library drops the first one when it knows the class.
    const known = words.filter((w) => cn(`${w} ${w}`) === w);
    expect(known.length).toBeGreaterThan(1000);
    expect(words.filter((w) => own(`${w} ${w}`) !== cn(`${w} ${w}`))).toEqual([]);
    // Every pair takes three seconds, every seventh one a half.
    const other: string[] = [];
    known.forEach((a, i) => {
      for (let k = i % 7; k < known.length; k += 7) if (own(`${a} ${known[k]}`) !== cn(`${a} ${known[k]}`)) other.push(`${a} ${known[k]}`);
    });
    expect(other).toEqual([]);
  });
});
