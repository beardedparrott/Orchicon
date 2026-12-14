import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import {
  NAV_GROUPS,
  getActiveDomain,
  getActiveItem,
  getBreadcrumbs,
  visibleNavGroups,
} from "./nav-config";

// nav-config.test.ts — AC1 and AC3: the Manage Server entry exists ONCE, in the Control
// group, carrying the desktopOnly marker; a browser NEVER sees it through ANY path
// (groups, active item, active domain, breadcrumbs).

describe("the desktopOnly nav gate", () => {
  it("puts Manage Server in the Control group", () => {
    const control = NAV_GROUPS.find((g) => g.label === "Control");
    expect(control, "the Control group must still exist").toBeTruthy();
    const item = control?.items.find((it) => it.to === "/manage-server");
    expect(item, "Control must carry the Manage Server entry").toBeTruthy();
    expect(item?.label).toBe("Manage Server");
    expect(item?.desktopOnly).toBe(true);
  });

  it("renders no trace of it in a browser — no group, no item, no notice", () => {
    const groups = visibleNavGroups(false);
    for (const group of groups) {
      for (const item of group.items) {
        expect(item.to).not.toBe("/manage-server");
        // Absence means absence: no placeholder, no disabled entry, no "see the
        // desktop app" row smuggled in under another path.
        expect(item.label.toLowerCase()).not.toContain("manage server");
      }
    }
    expect(JSON.stringify(groups)).not.toContain("manage-server");
  });

  it("renders it in the desktop shell, inside Control", () => {
    const groups = visibleNavGroups(true);
    const control = groups.find((g) => g.label === "Control");
    expect(control?.items.some((it) => it.to === "/manage-server")).toBe(true);
  });

  it("keeps the admin filter composing with the desktop filter", () => {
    // The browser view must still show Control (Webhooks/Adapters/Settings), so the
    // filter narrows the group rather than dropping it.
    const control = visibleNavGroups(false).find((g) => g.label === "Control");
    expect(control).toBeTruthy();
    expect(control?.items.length).toBeGreaterThan(0);
  });
});

describe("resolvers cannot resolve a filtered-out item", () => {
  it("resolves Manage Server in the desktop shell", () => {
    expect(getActiveItem("/manage-server", true)?.to).toBe("/manage-server");
    expect(getActiveDomain("/manage-server", true)?.label).toBe("Control");
    expect(getBreadcrumbs("/manage-server", true)).toEqual([
      { label: "Control" },
      { label: "Manage Server", to: "/manage-server" },
    ]);
  });

  it("resolves NOTHING for it in a browser", () => {
    expect(getActiveItem("/manage-server", false)).toBeNull();
    expect(getActiveDomain("/manage-server", false)).toBeNull();
    expect(getBreadcrumbs("/manage-server", false)).toEqual([]);
  });

  it("still resolves ordinary entries in both clients", () => {
    for (const desktop of [false, true]) {
      expect(getActiveItem("/settings", desktop)?.label).toBe("Settings");
      expect(getActiveDomain("/settings", desktop)?.label).toBe("Control");
    }
  });
});

describe("no consumer can bypass the gate", () => {
  it("app-shell enumerates the nav only through visibleNavGroups", () => {
    const src = readFileSync(new URL("../components/app-shell.tsx", import.meta.url), "utf8");
    expect(src).toContain("visibleNavGroups(");
    // The second path this test exists to prevent.
    expect(src).not.toContain("NAV_GROUPS.map(");
  });

  it("breadcrumbs pass the desktop signal through", () => {
    const src = readFileSync(new URL("../components/breadcrumbs.tsx", import.meta.url), "utf8");
    expect(src).toContain("getBreadcrumbs(path, isDesktop())");
  });
});

// /files — the full-page file browser. It must exist in BOTH clients (Wails
// desktop AND the browser Web build), which is what `desktopOnly` being UNSET
// means. A `desktopOnly: true` here would silently remove the page from the web
// build, which is the one regression this block exists to catch.
describe("/files is a Work entry in both clients", () => {
  const filesItems = NAV_GROUPS.flatMap((g) =>
    g.items.filter((it) => it.to === "/files").map((it) => ({ group: g.label, item: it })),
  );

  it("is enumerated exactly once, in Work, with desktopOnly unset", () => {
    expect(filesItems).toHaveLength(1);
    expect(filesItems[0].group).toBe("Work");
    expect(filesItems[0].item.label).toBe("Files");
    // UNSET, not `false`: `desktopOnly: false` would read as a deliberate
    // web-only decision rather than "no restriction".
    expect(filesItems[0].item.desktopOnly).toBeUndefined();
  });

  it("resolves in the browser and in the desktop shell alike", () => {
    for (const desktop of [false, true]) {
      const work = visibleNavGroups(desktop).find((g) => g.label === "Work");
      expect(work, `Work group must exist (desktop=${desktop})`).toBeTruthy();
      expect(work?.items.some((it) => it.to === "/files")).toBe(true);
      expect(getActiveItem("/files", desktop)?.label).toBe("Files");
      expect(getActiveItem("/files", desktop)?.to).toBe("/files");
      expect(getActiveDomain("/files", desktop)?.label).toBe("Work");
      expect(getBreadcrumbs("/files", desktop)).toEqual([
        { label: "Work" },
        { label: "Files", to: "/files" },
      ]);
    }
  });

  it("does not steal the Projects entry's active state", () => {
    // /files and /projects are siblings; a prefix match on the wrong one would
    // highlight Projects while the operator is on the file browser.
    expect(getActiveItem("/files", false)?.to).toBe("/files");
    expect(getActiveItem("/projects", false)?.to).toBe("/projects");
    // ...and resolving /projects is unaffected by the new sibling.
    expect(getBreadcrumbs("/projects", false)).toEqual([
      { label: "Work" },
      { label: "Projects", to: "/projects" },
    ]);
  });
});

// Ops Deck sits under Overview, right after Dashboard (feature: Ops Deck, child 2).
// The page's header breadcrumb reads "Overview › Ops Deck" — derived automatically by
// getBreadcrumbs, which is why the nav entry is the only file that needed to know.
describe("Overview › Ops Deck", () => {
  it("is the second entry of NAV_GROUPS[0], right after Dashboard", () => {
    const overview = NAV_GROUPS[0];
    expect(overview.label).toBe("Overview");
    expect(overview.items[0].label).toBe("Dashboard");
    expect(overview.items[1].label).toBe("Ops Deck");
    expect(overview.items[1].to).toBe("/ops-deck");
    expect(overview.items[1].badge).toBe("NEW");
  });

  it("resolves the breadcrumb Overview › Ops Deck in browser and desktop alike", () => {
    for (const desktop of [false, true]) {
      expect(getActiveDomain("/ops-deck", desktop)?.label).toBe("Overview");
      expect(getActiveItem("/ops-deck", desktop)?.label).toBe("Ops Deck");
      expect(getBreadcrumbs("/ops-deck", desktop)).toEqual([
        { label: "Overview" },
        { label: "Ops Deck", to: "/ops-deck" },
      ]);
    }
  });

  it("does not steal Dashboard's active state and is not stolen by it", () => {
    expect(getActiveItem("/dashboard", false)?.to).toBe("/dashboard");
    expect(getActiveItem("/ops-deck", false)?.to).toBe("/ops-deck");
  });

  it("is reachable through the only nav enumerator", () => {
    for (const desktop of [false, true]) {
      const overview = visibleNavGroups(desktop).find((g) => g.label === "Overview");
      expect(overview?.items.some((it) => it.to === "/ops-deck")).toBe(true);
    }
  });
});

// Messaging (epic 9/11) sits in Control between Adapters and Settings. Both clients see it:
// it is NOT desktopOnly and NOT admin-gated — the entry itself is ordinary; the page renders a
// read-only view for users without the messaging:write entitlement.
describe("Control › Messaging", () => {
  it("lists Messaging in Control in browser and desktop", () => {
    for (const desktop of [false, true]) {
      const control = visibleNavGroups(desktop).find((g) => g.label === "Control");
      expect(control, `Control group must exist (desktop=${desktop})`).toBeTruthy();
      const item = control?.items.find((it) => it.to === "/messaging");
      expect(item, `Control must carry the Messaging entry (desktop=${desktop})`).toBeTruthy();
      expect(item?.label).toBe("Messaging");
      expect(item?.badge).toBe("NEW");
      expect(item?.desktopOnly).toBeUndefined();
      expect(item?.admin).toBeUndefined();
      // Position: right after Adapters, before Settings.
      const labels = control?.items.map((it) => it.label) ?? [];
      expect(labels.indexOf("Messaging")).toBe(labels.indexOf("Adapters") + 1);
      expect(labels.indexOf("Messaging")).toBe(labels.indexOf("Settings") - 1);
    }
  });

  it("resolves the breadcrumb Control › Messaging", () => {
    for (const desktop of [false, true]) {
      expect(getActiveDomain("/messaging", desktop)?.label).toBe("Control");
      expect(getActiveItem("/messaging", desktop)?.label).toBe("Messaging");
      expect(getBreadcrumbs("/messaging", desktop)).toEqual([
        { label: "Control" },
        { label: "Messaging", to: "/messaging" },
      ]);
    }
  });

  it("does not steal the Adapters entry's active state", () => {
    expect(getActiveItem("/messaging", false)?.to).toBe("/messaging");
    expect(getActiveItem("/adapters", false)?.to).toBe("/adapters");
  });
});
