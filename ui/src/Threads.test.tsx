import { describe, it, expect, vi, afterEach, type Mock } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import Threads from "./Threads";

function threadList(list: unknown, ok = true, starred: unknown[] = []) {
  // The list comes in its envelope, as the API sends it. The rail reads two:
  // the recent page and the starred list, told apart by the query.
  const envelope = (l: unknown) =>
    Array.isArray(l) ? { items: l, next_cursor: null } : l;
  const body = envelope(list);
  const stars = envelope(starred);
  const fetchMock = vi.fn(async (url: string) => ({
    ok,
    status: ok ? 200 : 500,
    json: async () => (url.includes("starred=true") ? stars : body),
  }));
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

/** The two loads the rail makes, so a count of the requests after them starts at 0. */
const loads = 2;

afterEach(() => vi.unstubAllGlobals());

const days = (n: number) => new Date(Date.now() - n * 86400000).toISOString();

// Both from today: the rail says "Recents" only over today's threads.
const two = [
  { id: "7", title: "How does shipping work?", created_at: days(0) },
  { id: "3", title: "Where does the token come from?", created_at: days(0) },
];

describe("Threads", () => {
  it("loads the list and shows the titles", async () => {
    threadList(two);
    render(<Threads activeId={null} onSelect={() => {}} version={0} />);
    expect(await screen.findByText("How does shipping work?")).toBeTruthy();
    expect(screen.getByText("Where does the token come from?")).toBeTruthy();
  });

  it("marks the open thread", async () => {
    threadList(two);
    render(<Threads activeId="3" onSelect={() => {}} version={0} />);
    const active = await screen.findByRole("button", {
      name: "Where does the token come from?",
    });
    expect(active.getAttribute("aria-current")).toBe("true");
    expect(
      screen
        .getByRole("button", { name: "How does shipping work?" })
        .getAttribute("aria-current"),
    ).toBeNull();
  });

  it("passes the choice upwards", async () => {
    threadList(two);
    const onSelect = vi.fn();
    render(<Threads activeId={null} onSelect={onSelect} version={0} />);
    const user = userEvent.setup();
    await user.click(
      await screen.findByRole("button", {
        name: "Where does the token come from?",
      }),
    );
    expect(onSelect).toHaveBeenCalledWith("3");
  });

  // The model-written title replaces the placeholder in a background goroutine
  // with no way to push it. Without a reload the sidebar shows the truncated
  // question until someone reloads the page.
  it("reloads when the version changes", async () => {
    const fetchMock = threadList(two);
    const { rerender } = render(
      <Threads activeId={null} onSelect={() => {}} version={0} />,
    );
    await screen.findByText("How does shipping work?");
    rerender(<Threads activeId={null} onSelect={() => {}} version={1} />);
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2 * loads));
  });

  // A list that cannot be loaded is not an error banner: the rail keeps its
  // shape and asking a new question, which lives above this component, still
  // works.
  it("stays quiet when the server refuses the list", async () => {
    threadList(null, false);
    render(<Threads activeId={null} onSelect={() => {}} version={0} />);
    const list = await screen.findByRole("navigation", { name: "Threads" });
    expect(within(list).queryAllByRole("button")).toHaveLength(0);
  });

  // A turn being written no longer closes the rail. The answer is parked on
  // its own thread and goes on arriving there, so reading something else
  // while it lands costs nothing.
  it("opens another thread while an answer is streaming", async () => {
    threadList(two);
    const onSelect = vi.fn();
    render(
      <Threads activeId="7" onSelect={onSelect} version={0} busy busyId="7" />,
    );
    const other = await screen.findByRole("button", {
      name: "Where does the token come from?",
    });
    expect((other as HTMLButtonElement).disabled).toBe(false);
    const user = userEvent.setup();
    await user.click(other);
    expect(onSelect).toHaveBeenCalledWith("3");
  });

  // ../loom's sections: the starred threads first under their own heading,
  // then the recent ones under "Recents". Starred is read separately, so a
  // star holds on a thread the 30 newest no longer carry.
  describe("sections", () => {
    const older = {
      id: "1",
      title: "Asked long ago",
      created_at: days(40),
      starred: true,
    };

    it("heads the recent threads and files the starred ones above them", async () => {
      threadList(two, true, [{ ...two[1], starred: true }, older]);
      render(<Threads activeId={null} onSelect={() => {}} version={0} />);
      const nav = await screen.findByRole("navigation", { name: "Threads" });
      const starred = within(nav).getByText("Starred");
      const recents = within(nav).getByText("Recents");
      expect(
        starred.compareDocumentPosition(recents) &
          Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();

      // The starred section carries the old thread the page does not.
      const starredRows = within(
        starred.parentElement as HTMLElement,
      ).getAllByRole("button", { name: /^(?!Actions)/ });
      expect(starredRows.map((b) => b.textContent)).toEqual([
        "Where does the token come from?",
        "Asked long ago",
      ]);
      // And a starred thread is not listed a second time under Recents.
      const recentRows = within(
        recents.parentElement as HTMLElement,
      ).getAllByRole("button", { name: /^(?!Actions)/ });
      expect(recentRows.map((b) => b.textContent)).toEqual([
        "How does shipping work?",
      ]);
    });

    it("keeps the day groups under Recents, each on a heading's 20px", async () => {
      threadList([
        { id: "9", title: "Asked this morning", created_at: days(0) },
        { id: "4", title: "Asked earlier in the week", created_at: days(3) },
      ]);
      render(<Threads activeId={null} onSelect={() => {}} version={0} />);
      await screen.findByText("Recents");
      expect(screen.queryByText("Today")).toBeNull();
      expect(screen.getByText("This week").className).toContain("mt-5");
    });

    // "Recents" over a "This week" is two labels stacked on the same rows,
    // and it read as a Recents group with nothing in it the morning after
    // the day's only thread was deleted. With nothing from today the day
    // label heads the section, on a section heading's 20px.
    it("drops the Recents heading when nothing is from today", async () => {
      threadList([
        { id: "4", title: "Asked earlier in the week", created_at: days(3) },
      ]);
      render(<Threads activeId={null} onSelect={() => {}} version={0} />);
      await screen.findByRole("button", { name: "Asked earlier in the week" });
      expect(screen.queryByText("Recents")).toBeNull();
      expect(screen.getByText("This week").className).toContain("mt-5");
    });
  });

  describe("the row menu", () => {
    /** Opens the menu on one row and hands back the user-event session. */
    async function openMenu(title: string) {
      const user = userEvent.setup();
      await user.click(
        await screen.findByRole("button", { name: "Actions for " + title }),
      );
      return user;
    }

    it("offers Star first, and moves the row under Starred on the spot", async () => {
      threadList(two);
      const onStarred = vi.fn();
      render(
        <Threads
          activeId={null}
          onSelect={() => {}}
          version={0}
          onStarred={onStarred}
        />,
      );
      const user = await openMenu("Where does the token come from?");
      const items = screen.getAllByRole("menuitem");
      expect(items[0]).toBe(screen.getByRole("menuitem", { name: "Star" }));

      (fetch as unknown as Mock).mockResolvedValueOnce({
        ok: true,
        status: 204,
      });
      await user.click(items[0]);

      expect(fetch).toHaveBeenCalledWith("/api/threads/3/star", {
        method: "POST",
      });
      expect(onStarred).toHaveBeenCalled();
      const starred = await screen.findByText("Starred");
      expect(
        within(starred.parentElement as HTMLElement).getByRole("button", {
          name: "Where does the token come from?",
        }),
      ).toBeTruthy();
      // Once, not twice: the row left Recents.
      expect(
        screen.getAllByRole("button", {
          name: "Where does the token come from?",
        }),
      ).toHaveLength(1);

      // And back: the entry now reads Unstar and takes the row out again.
      await openMenu("Where does the token come from?");
      const unstar = screen.getAllByRole("menuitem")[0];
      expect(unstar).toBe(screen.getByRole("menuitem", { name: "Unstar" }));
      (fetch as unknown as Mock).mockResolvedValueOnce({
        ok: true,
        status: 204,
      });
      await user.click(unstar);
      expect(fetch).toHaveBeenCalledWith("/api/threads/3/unstar", {
        method: "POST",
      });
      await waitFor(() => expect(screen.queryByText("Starred")).toBeNull());
      expect(
        screen.getByRole("button", { name: "Where does the token come from?" }),
      ).toBeTruthy();
    });

    // Deleting the thread being written would pull the record out from under
    // the answer still landing on it. Only that one: every other row keeps
    // its actions, because nothing is being written into it.
    it("is withheld from the thread being written, and from no other", async () => {
      threadList(two);
      render(
        <Threads
          activeId="7"
          onSelect={() => {}}
          version={0}
          busy
          busyId="7"
        />,
      );
      await screen.findByRole("button", { name: "How does shipping work?" });
      expect(
        screen.queryByRole("button", {
          name: "Actions for How does shipping work?",
        }),
      ).toBeNull();
      expect(
        screen.getByRole("button", {
          name: "Actions for Where does the token come from?",
        }),
      ).toBeTruthy();
    });

    it("deletes the thread once the dialog is confirmed, and not before", async () => {
      threadList(two);
      const onDeleted = vi.fn();
      render(
        <Threads
          activeId={null}
          onSelect={() => {}}
          version={0}
          onDeleted={onDeleted}
        />,
      );
      const user = await openMenu("How does shipping work?");

      await user.click(screen.getByRole("menuitem", { name: "Delete" }));
      expect(fetch).toHaveBeenCalledTimes(loads); // the list loads, and nothing more

      (fetch as unknown as Mock).mockResolvedValueOnce({
        ok: true,
        status: 204,
      });
      await user.click(screen.getByRole("button", { name: "Delete" }));

      expect(fetch).toHaveBeenCalledWith("/api/threads/7", {
        method: "DELETE",
      });
      expect(onDeleted).toHaveBeenCalledWith("7");
      expect(
        screen.queryByRole("button", { name: "How does shipping work?" }),
      ).toBeNull();
    });

    it("writes the typed title and shows it", async () => {
      threadList(two);
      const onRenamed = vi.fn();
      render(
        <Threads
          activeId={null}
          onSelect={() => {}}
          version={0}
          onRenamed={onRenamed}
        />,
      );
      const user = await openMenu("How does shipping work?");

      await user.click(screen.getByRole("menuitem", { name: "Rename" }));
      const box = screen.getByRole("textbox", { name: "Thread title" });
      await user.clear(box);
      await user.type(box, "Shipping, end to end");
      (fetch as unknown as Mock).mockResolvedValueOnce({
        ok: true,
        status: 204,
      });
      await user.click(screen.getByRole("button", { name: "Save" }));

      expect(fetch).toHaveBeenCalledWith("/api/threads/7", {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ title: "Shipping, end to end" }),
      });
      expect(onRenamed).toHaveBeenCalled();
      expect(
        screen.getByRole("button", { name: "Shipping, end to end" }),
      ).toBeTruthy();
    });

    // A title the server refuses (too long, say) is the reader's to fix: a
    // Save that silently did nothing left them guessing.
    it("keeps the dialog and says why the server refused the title", async () => {
      threadList(two);
      render(<Threads activeId={null} onSelect={() => {}} version={0} />);
      const user = await openMenu("How does shipping work?");

      await user.click(screen.getByRole("menuitem", { name: "Rename" }));
      const box = screen.getByRole("textbox", { name: "Thread title" });
      await user.clear(box);
      await user.type(box, "a".repeat(70));
      (fetch as unknown as Mock).mockResolvedValueOnce({
        ok: false,
        status: 400,
        text: async () => "title is too long\n",
      });
      await user.click(screen.getByRole("button", { name: "Save" }));

      expect((await screen.findByRole("alert")).textContent).toBe(
        "title is too long",
      );
      expect(
        screen.getByRole("textbox", { name: "Thread title" }),
      ).toBeTruthy();

      // Cancelled and opened again, the dialog does not carry the old refusal.
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      expect(screen.queryByRole("dialog")).toBeNull();
      await user.click(
        screen.getByRole("button", {
          name: "Actions for How does shipping work?",
        }),
      );
      await user.click(screen.getByRole("menuitem", { name: "Rename" }));
      expect(screen.queryByRole("alert")).toBeNull();
    });

    // A row dropped from a delete the server refused would be a lie: the
    // thread is still there on the next reload.
    it("keeps the row and the dialog when the delete fails", async () => {
      threadList(two);
      const onDeleted = vi.fn();
      render(
        <Threads
          activeId={null}
          onSelect={() => {}}
          version={0}
          onDeleted={onDeleted}
        />,
      );
      const user = await openMenu("How does shipping work?");

      await user.click(screen.getByRole("menuitem", { name: "Delete" }));
      (fetch as unknown as Mock).mockResolvedValueOnce({
        ok: false,
        status: 500,
      });
      await user.click(screen.getByRole("button", { name: "Delete" }));

      expect(onDeleted).not.toHaveBeenCalled();
      expect(screen.getByRole("dialog")).toBeTruthy();
      expect(
        screen.getByRole("button", { name: "How does shipping work?" }),
      ).toBeTruthy();
    });
  });
});

describe("Threads, the latest 30", () => {
  it("opens the Threads page from the foot of the list", async () => {
    threadList(two);
    const onAllThreads = vi.fn();
    render(
      <Threads
        activeId={null}
        onSelect={() => {}}
        version={0}
        onAllThreads={onAllThreads}
      />,
    );
    const user = userEvent.setup();
    await user.click(
      await screen.findByRole("button", { name: "All threads" }),
    );
    expect(onAllThreads).toHaveBeenCalledTimes(1);
    // A door, not a place: never marked current.
    expect(
      screen
        .getByRole("button", { name: "All threads" })
        .getAttribute("aria-current"),
    ).toBe(null);
  });
});
