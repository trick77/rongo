import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, waitFor } from "@testing-library/react";
import {
  RAIL_DEFAULT,
  RAIL_MAX,
  RAIL_MIN,
  RailResizer,
  clampRail,
  displayedWidth,
  storedRailWidth,
} from "./RailResizer";

const handle = () => document.querySelector(".rail-resizer") as HTMLElement;
const pref = () =>
  document.documentElement.style.getPropertyValue("--rail-pref");
const stored = () => localStorage.getItem("rongo.rail-width");
const valuenow = () => Number(handle().getAttribute("aria-valuenow"));

/** Press on the handle at the current border, so a move to x yields a width of x. */
const grab = (h: HTMLElement, pointerId = 1, pointerType = "mouse") =>
  fireEvent.pointerDown(h, {
    pointerId,
    pointerType,
    button: 0,
    clientX: valuenow(),
  });

/** jsdom reports 1024 by default; the clamp keys on 40vw, so tests set it. */
function withViewport(width: number) {
  Object.defineProperty(document.documentElement, "clientWidth", {
    configurable: true,
    value: width,
  });
}

beforeEach(() => {
  localStorage.clear();
  withViewport(1600); // 40vw = 640, so the 520 max is the binding cap
  document.documentElement.style.removeProperty("--rail-pref");
});
afterEach(() => {
  cleanup();
  document.body.classList.remove("resizing");
  vi.restoreAllMocks();
});

describe("clampRail", () => {
  it("holds the bounds and rounds", () => {
    expect(clampRail(400)).toBe(400);
    expect(clampRail(20)).toBe(RAIL_MIN);
    expect(clampRail(9999)).toBe(RAIL_MAX);
    expect(clampRail(362.6)).toBe(363);
  });
});

describe("storedRailWidth", () => {
  it("falls back to the default when nothing is stored", () => {
    expect(storedRailWidth()).toBe(RAIL_DEFAULT);
  });

  // A hand-edited or half-written value must not widen the rail to NaN.
  it("rejects junk", () => {
    localStorage.setItem("rongo.rail-width", "wide please");
    expect(storedRailWidth()).toBe(RAIL_DEFAULT);
  });
});

describe("RailResizer", () => {
  it("exposes the separator semantics screen readers need", () => {
    render(<RailResizer />);
    const h = handle();
    expect(h.getAttribute("role")).toBe("separator");
    expect(h.getAttribute("aria-orientation")).toBe("vertical");
    expect(h.getAttribute("aria-valuenow")).toBe(String(RAIL_DEFAULT));
    expect(h.getAttribute("aria-valuemin")).toBe(String(RAIL_MIN));
    expect(h.getAttribute("aria-valuemax")).toBe(String(RAIL_MAX));
    expect(h.tabIndex).toBe(0);
  });

  it("paints the stored width on mount", () => {
    localStorage.setItem("rongo.rail-width", "420");
    render(<RailResizer />);
    expect(pref()).toBe("420px");
    expect(valuenow()).toBe(420);
  });

  it("widens and narrows with the arrow keys, and persists", () => {
    render(<RailResizer />);
    fireEvent.keyDown(handle(), { key: "ArrowRight" });
    expect(pref()).toBe(RAIL_DEFAULT + 16 + "px");
    expect(stored()).toBe(String(RAIL_DEFAULT + 16));

    fireEvent.keyDown(handle(), { key: "ArrowLeft" });
    expect(pref()).toBe(RAIL_DEFAULT + "px");
    expect(stored()).toBe(String(RAIL_DEFAULT));
  });

  it("resets to the default on Home", () => {
    localStorage.setItem("rongo.rail-width", "480");
    render(<RailResizer />);
    fireEvent.keyDown(handle(), { key: "Home" });
    expect(valuenow()).toBe(RAIL_DEFAULT);
    expect(stored()).toBe(String(RAIL_DEFAULT));
  });

  it("resizes on a pointer drag and stores once, on release", () => {
    render(<RailResizer />);
    const h = handle();
    grab(h);
    fireEvent.pointerMove(h, { pointerId: 1, clientX: 420 });
    expect(pref()).toBe("420px");
    expect(stored()).toBeNull(); // nothing written mid-drag

    fireEvent.pointerUp(h, { pointerId: 1 });
    expect(valuenow()).toBe(420);
    expect(stored()).toBe("420");
    expect(document.body.classList.contains("resizing")).toBe(false);
  });

  // Regression: pointerup used to commit the width captured when the drag began, so
  // a real browser (which batches the moves into one render) snapped back.
  it("commits the last dragged width, not the width at pointerdown", () => {
    render(<RailResizer />);
    const h = handle();
    grab(h);
    fireEvent.pointerMove(h, { pointerId: 1, clientX: 420 });
    fireEvent.pointerMove(h, { pointerId: 1, clientX: 470 });
    fireEvent.pointerUp(h, { pointerId: 1 });
    expect(valuenow()).toBe(470);
    expect(stored()).toBe("470");
    expect(pref()).toBe("470px");
  });

  // Review finding in ../transmission-ui: the drag used the raw clientX, so grabbing
  // the handle off-centre snapped the border to the pointer.
  it("moves by the grab offset, not to the pointer", () => {
    render(<RailResizer />);
    const h = handle();
    fireEvent.pointerDown(h, {
      pointerId: 1,
      pointerType: "mouse",
      button: 0,
      clientX: RAIL_DEFAULT + 6, // 6px right of the border
    });
    fireEvent.pointerMove(h, { pointerId: 1, clientX: RAIL_DEFAULT + 36 });
    expect(pref()).toBe(RAIL_DEFAULT + 30 + "px"); // travelled +30, not to the pointer
    fireEvent.pointerUp(h, { pointerId: 1 });
    expect(valuenow()).toBe(RAIL_DEFAULT + 30);
  });

  // Review finding: releasePointerCapture throws NotFoundError once the pointer is
  // gone, which is the pointercancel case, and the throw skipped the commit.
  it("commits before it releases capture, and swallows a throw", () => {
    render(<RailResizer />);
    const h = handle();
    const order: string[] = [];
    h.hasPointerCapture = () => true;
    h.releasePointerCapture = () => {
      order.push("release");
      throw new DOMException("gone", "NotFoundError");
    };

    grab(h);
    fireEvent.pointerMove(h, { pointerId: 1, clientX: 420 });
    fireEvent.pointerCancel(h, { pointerId: 1 });

    expect(valuenow()).toBe(420);
    expect(stored()).toBe("420"); // committed despite the throw
    expect(order).toEqual(["release"]);
  });

  it("resets on a double tap", () => {
    const clock = vi.spyOn(performance, "now");
    localStorage.setItem("rongo.rail-width", "480");
    render(<RailResizer />);
    const h = handle();
    clock.mockReturnValue(1000);
    fireEvent.pointerDown(h, { pointerId: 1, pointerType: "touch" });
    fireEvent.pointerUp(h, { pointerId: 1 });
    clock.mockReturnValue(1200);
    fireEvent.pointerDown(h, { pointerId: 1, pointerType: "touch" });
    expect(valuenow()).toBe(RAIL_DEFAULT);
    expect(stored()).toBe(String(RAIL_DEFAULT));
  });

  // The reset is the tablet's only way back to the default, so it is a TOUCH
  // gesture. A mouse has the arrow keys and Home, and letting it reset meant an
  // ordinary double-click near the border threw a stored width away: the strip
  // straddles the border, so the click need not even be aimed at the handle.
  it("does not reset on a mouse double-click", () => {
    const clock = vi.spyOn(performance, "now");
    localStorage.setItem("rongo.rail-width", "480");
    render(<RailResizer />);
    const h = handle();

    clock.mockReturnValue(1000);
    fireEvent.pointerDown(h, { pointerId: 1, pointerType: "mouse", button: 0 });
    fireEvent.pointerUp(h, { pointerId: 1 });
    clock.mockReturnValue(1100); // well inside the tap window
    fireEvent.pointerDown(h, { pointerId: 1, pointerType: "mouse", button: 0 });
    fireEvent.pointerUp(h, { pointerId: 1 });

    expect(valuenow()).toBe(480); // the rail width survives the double-click
    expect(localStorage.getItem("rongo.rail-width")).toBe("480");
  });

  // Review finding: the arrow keys stepped the preference while the drag stepped
  // the rendered edge, so above the 40vw cap the first presses moved nothing on
  // screen. The width is computed from the viewport now, never measured.
  it("narrows from the edge the user can see, not from a hidden preference", () => {
    withViewport(1100); // 40vw = 440, so a stored 520 shows as 440
    localStorage.setItem("rongo.rail-width", "520");
    render(<RailResizer />);

    fireEvent.keyDown(handle(), { key: "ArrowLeft" });
    expect(valuenow()).toBe(424); // 440 - 16, the edge that actually moved
  });

  it("mirrors the CSS clamp it stands in for", () => {
    withViewport(1600); // 40vw = 640, so the 520 max wins
    expect(displayedWidth(520)).toBe(520);
    expect(displayedWidth(200)).toBe(RAIL_MIN);
    withViewport(1100); // 40vw = 440 wins over the max
    expect(displayedWidth(520)).toBe(440);
    withViewport(600); // 40vw = 240, below the min, so the min wins
    expect(displayedWidth(400)).toBe(RAIL_MIN);
  });

  // Review finding: body.resizing had no unmount cleanup, and it disables the
  // cursor and selection page-wide.
  it("clears the resizing class if it is unmounted mid-drag", () => {
    const view = render(<RailResizer />);
    grab(handle());
    expect(document.body.classList.contains("resizing")).toBe(true);
    view.unmount();
    expect(document.body.classList.contains("resizing")).toBe(false);
  });

  // Review finding: a drag on a capped viewport threw the wider preference away.
  // The first fix kept storage but still painted the capped number, which left
  // two live widths for one preference. Assert all three move together.
  it("grows the preference from a capped drag, in storage and in the paint", () => {
    withViewport(1100); // 40vw = 440; the stored 520 is held back on screen
    localStorage.setItem("rongo.rail-width", "520");
    render(<RailResizer />);
    const h = handle();

    fireEvent.pointerDown(h, {
      pointerId: 1,
      pointerType: "mouse",
      button: 0,
      clientX: 440,
    });
    fireEvent.pointerMove(h, { pointerId: 1, clientX: 465 }); // +25
    fireEvent.pointerUp(h, { pointerId: 1 });

    // 520 + 25 runs into the 520 max, so the preference stays 520 — and is NOT
    // cut down to the 440 the viewport was showing.
    expect(stored()).toBe(String(RAIL_MAX));
    expect(pref()).toBe(RAIL_MAX + "px"); // one number, not two
    // The separator sits at the capped edge, so that is what it announces:
    // saying 520 would describe a rail that is not on screen.
    expect(valuenow()).toBe(440);
  });

  // Review finding: travel was always added to the preference, so under the cap a
  // narrowing drag had a dead zone as wide as the gap between the two. Pulling the
  // edge 40px left moved nothing on screen AND wrote 480 back: the narrowing was
  // neither honoured nor preserved.
  it("narrows from the first pixel when the cap is holding the edge back", () => {
    withViewport(1100); // cap 440, so a stored 520 shows as 440
    localStorage.setItem("rongo.rail-width", "520");
    render(<RailResizer />);
    const h = handle();

    fireEvent.pointerDown(h, {
      pointerId: 1,
      pointerType: "mouse",
      button: 0,
      clientX: 440, // the edge the user can see
    });
    fireEvent.pointerMove(h, { pointerId: 1, clientX: 400 }); // pull 40px left
    expect(pref()).toBe("400px"); // tracked the pointer, no dead zone
    fireEvent.pointerUp(h, { pointerId: 1 });
    expect(stored()).toBe("400"); // and the narrowing was kept
  });

  // Review finding: aria-valuenow is computed from the viewport, but CSS repaints
  // the edge on a resize while React does not re-render, so the separator went on
  // announcing the width from the last render — wrong as the preference and wrong
  // as the edge at once.
  it("re-announces the edge when the window changes size", async () => {
    withViewport(1600); // cap is the plain 520 max
    localStorage.setItem("rongo.rail-width", "520");
    render(<RailResizer />);
    expect(valuenow()).toBe(520);

    withViewport(1100); // 40vw = 440 now binds
    fireEvent(window, new Event("resize"));
    await waitFor(() => expect(valuenow()).toBe(440));
    expect(handle().getAttribute("aria-valuemax")).toBe("440");
  });

  // Regression: the handle was moved to 1px inside the border to stop it covering
  // the scrollbar, which put 9 of its 10px over the content. A double-click 2px
  // past the border then hit the double-tap branch and silently reset a stored
  // width to the default. The strip has to stay mostly on the rail's side.
  it("keeps all but a few pixels of the strip off the content", () => {
    render(<RailResizer />);
    const left = handle().style.left;
    // calc(var(--rail-w) - Npx): N is how far the strip reaches back over the
    // rail, and 10px wide means 10 - N hangs over the content.
    const inset = Number(/-\s*(\d+)px/.exec(left)?.[1]);
    expect(inset).toBeGreaterThanOrEqual(7); // at most 3px over the content
  });
});
