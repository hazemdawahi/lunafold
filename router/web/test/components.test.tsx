// @vitest-environment happy-dom
import { toast } from "sonner";
import { afterEach, describe, expect, it } from "vitest";
import { Sidebar, SidebarContent, SidebarProvider, SidebarTrigger } from "../src/components/ui/sidebar.tsx";
import { Toaster } from "../src/components/ui/sonner.tsx";
import { app } from "../src/state/app.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// The two places where src/components/ui differs from shadcn/ui's own source (D-142).

let root: HTMLElement | null = null;
afterEach(() => {
  toast.dismiss();
  if (root) render(null, root);
  root?.remove();
  root = null;
  app.set({ theme: "auto" });
});

function mount(): HTMLElement {
  root = document.createElement("div");
  document.body.appendChild(root);
  return root;
}

async function settle(): Promise<void> {
  for (let i = 0; i < 10; i++) await flush();
}

describe("shadcn/ui components as changed for this page", () => {
  it("the sidebar opens and closes without writing a cookie", async () => {
    const el = mount();
    render(
      <SidebarProvider>
        <Sidebar>
          <SidebarContent>Sessions</SidebarContent>
        </Sidebar>
        <SidebarTrigger />
      </SidebarProvider>,
      el,
    );
    await settle();
    const state = () => el.querySelector('[data-slot="sidebar"]')!.getAttribute("data-state");
    expect(state()).toBe("expanded");
    el.querySelector<HTMLButtonElement>('[data-slot="sidebar-trigger"]')!.click();
    await settle();
    expect(state()).toBe("collapsed");
    expect(document.cookie).toBe("");
  });

  it("toasts take the theme of the page's own switch", async () => {
    const el = mount();
    render(<Toaster />, el);
    app.set({ theme: "dark" });
    toast("Saved");
    await settle();
    const theme = () => el.querySelector("[data-sonner-toaster]")?.getAttribute("data-sonner-theme");
    expect(el.textContent).toContain("Saved");
    expect(theme()).toBe("dark");
    app.set({ theme: "light" });
    await settle();
    expect(theme()).toBe("light");
  });
});
