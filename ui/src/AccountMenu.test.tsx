import { describe, it, expect, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AccountRow, initialsFor } from "./AccountMenu";

// ../loom's account row at the rail's foot: the reader, and the one way out.
describe("AccountRow", () => {
  it("shows initials, address and role, and keeps the menu shut", () => {
    render(
      <AccountRow email="ada.lovelace@example.com" admin onLogout={vi.fn()} />,
    );
    const trigger = screen.getByRole("button", { name: "Account menu" });
    expect(trigger.textContent).toContain("AL");
    expect(trigger.textContent).toContain("ada.lovelace@example.com");
    expect(trigger.textContent).toContain("Admin");
    expect(trigger.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByRole("menu")).toBeNull();
  });

  it("names a reader without admin rights a member", () => {
    render(
      <AccountRow email="bob@example.com" admin={false} onLogout={vi.fn()} />,
    );
    expect(
      screen.getByRole("button", { name: "Account menu" }).textContent,
    ).toContain("Member");
  });

  it("opens a menu whose one entry is Log out", async () => {
    const onLogout = vi.fn();
    const user = userEvent.setup();
    render(
      <AccountRow email="bob@example.com" admin={false} onLogout={onLogout} />,
    );

    await user.click(screen.getByRole("button", { name: "Account menu" }));
    const items = screen.getAllByRole("menuitem");
    expect(items.map((i) => i.textContent)).toEqual(["Log out"]);

    await user.click(items[0]);
    expect(onLogout).toHaveBeenCalledOnce();
    expect(screen.queryByRole("menu")).toBeNull();
  });

  it("closes on Escape and on a click elsewhere", async () => {
    const user = userEvent.setup();
    render(
      <>
        <p>elsewhere</p>
        <AccountRow email="bob@example.com" admin={false} onLogout={vi.fn()} />
      </>,
    );
    const trigger = screen.getByRole("button", { name: "Account menu" });

    await user.click(trigger);
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("menu")).toBeNull();

    await user.click(trigger);
    await user.click(screen.getByText("elsewhere"));
    expect(screen.queryByRole("menu")).toBeNull();

    // The trigger toggles.
    await user.click(trigger);
    await user.click(trigger);
    expect(screen.queryByRole("menu")).toBeNull();
  });
});

// The index line lives in the menu: not worth a permanent place on the rail.
// Only an index with errors shows outside it, as an ochre dot on the disc.
describe("AccountRow, the index status", () => {
  it("lists the status above Log out, and marks nothing while it is current", async () => {
    const user = userEvent.setup();
    render(
      <AccountRow
        email="bob@example.com"
        admin={false}
        index={{ ok: true, when: "13 min ago" }}
        onLogout={vi.fn()}
      />,
    );
    const trigger = screen.getByRole("button", { name: "Account menu" });
    expect(trigger.querySelector(".bg-ochre")).toBeNull();

    await user.click(trigger);
    const menu = screen.getByRole("menu");
    expect(menu.textContent).toContain("Index current · 13 min ago");
    // A status, not an entry: Log out stays the one thing to pick.
    expect(screen.getAllByRole("menuitem")).toHaveLength(1);
  });

  it("marks the disc ochre when the index has errors", async () => {
    const user = userEvent.setup();
    render(
      <AccountRow
        email="bob@example.com"
        admin={false}
        index={{ ok: false, when: "2 h ago" }}
        onLogout={vi.fn()}
      />,
    );
    const trigger = screen.getByRole("button", {
      name: "Account menu, index has errors",
    });
    expect(trigger.querySelector(".bg-ochre")).toBeTruthy();

    await user.click(trigger);
    expect(screen.getByRole("menu").textContent).toContain(
      "Index has errors · 2 h ago",
    );
  });

  it("says nothing about an index when there is no repo list", async () => {
    const user = userEvent.setup();
    render(
      <AccountRow email="bob@example.com" admin={false} onLogout={vi.fn()} />,
    );
    await user.click(screen.getByRole("button", { name: "Account menu" }));
    expect(screen.getByRole("menu").textContent).not.toContain("Index");
  });
});

describe("initialsFor", () => {
  it("takes the address's local part, split on its separators", () => {
    expect(initialsFor("ada.lovelace@example.com")).toBe("AL");
    expect(initialsFor("bob@example.com")).toBe("B");
    expect(initialsFor("j_doe-x@example.com")).toBe("JD");
    // The session gate falls back to an empty address on a network error.
    expect(initialsFor("")).toBe("?");
  });
});
