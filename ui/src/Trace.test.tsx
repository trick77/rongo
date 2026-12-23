import { StrictMode } from "react";
import { strict } from "./__tests__/helpers";
import { describe, it, expect } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import Trace from "./Trace";

const t0 = 1_000_000;
const steps = [
  { step: "understanding", at: t0 },
  { step: "gathering", at: t0 + 800 },
];

describe("Trace", () => {
  it("shows every step as a node on one continuous line, with nothing to shut", () => {
    // Progress is watched, never shut: while the turn runs there is no toggle on
    // screen at all, because the reader twice rejected a trace that hid live steps.
    const { container } = strict(
      <Trace steps={steps} state="running" startedAt={t0} />,
    );

    expect(screen.getByText("Understanding the question")).toBeTruthy();
    expect(screen.getByText("Reading the code")).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
    expect(container.querySelector(".trace-steps-open")).toBeTruthy();
  });

  it("rolls the steps up behind the closing row once the turn ends", () => {
    const { container, rerender } = render(
      <StrictMode>
        <Trace steps={steps} state="running" startedAt={t0} />
      </StrictMode>,
    );
    expect(container.querySelector(".trace-steps-open")).toBeTruthy();

    rerender(
      <StrictMode>
        <Trace steps={steps} state="done" startedAt={t0} endedAt={t0 + 2300} />
      </StrictMode>,
    );

    // The closing row stays: it is the row the reader is looking at, and the
    // toggle. The steps behind it are collapsed, not unmounted.
    expect(screen.getByText("Answered for an Analyst in 2 s")).toBeTruthy();
    expect(container.querySelector(".trace-steps-open")).toBeNull();
    expect(
      container.querySelector(".trace-steps")?.getAttribute("aria-hidden"),
    ).toBe("true");
    expect(screen.getByRole("button").getAttribute("aria-expanded")).toBe(
      "false",
    );
  });

  it("opens again on the chevron", () => {
    const { container, rerender } = render(
      <StrictMode>
        <Trace steps={steps} state="running" startedAt={t0} />
      </StrictMode>,
    );
    rerender(
      <StrictMode>
        <Trace steps={steps} state="done" startedAt={t0} endedAt={t0 + 2300} />
      </StrictMode>,
    );

    fireEvent.click(screen.getByRole("button"));

    expect(container.querySelector(".trace-steps-open")).toBeTruthy();
    expect(
      container.querySelector(".trace-steps")?.getAttribute("aria-hidden"),
    ).toBeNull();
  });

  it("comes back rolled up when it mounts on a turn that already closed", () => {
    // A superseded attempt reopened with Show, and a turn read out of the
    // record, both mount finished. There is no transition left to wait for, so
    // starting open would leave them expanded for good.
    const { container } = strict(
      <Trace steps={steps} state="failed" startedAt={t0} endedAt={t0 + 2300} />,
    );

    expect(container.querySelector(".trace-steps-open")).toBeNull();
    expect(screen.getByText("The turn failed after 2 s")).toBeTruthy();
  });

  it("does not shut a trace the reader opened, on a later state change", () => {
    // The roll-up fires on the running -> closed transition, once. A clarification
    // being answered is not a second excuse to close what the reader opened.
    const { container, rerender } = render(
      <StrictMode>
        <Trace steps={steps} state="running" startedAt={t0} />
      </StrictMode>,
    );
    rerender(
      <StrictMode>
        <Trace
          steps={steps}
          state="waiting"
          startedAt={t0}
          endedAt={t0 + 2300}
        />
      </StrictMode>,
    );
    fireEvent.click(screen.getByRole("button"));

    rerender(
      <StrictMode>
        <Trace
          steps={steps}
          state="decided"
          startedAt={t0}
          endedAt={t0 + 2300}
        />
      </StrictMode>,
    );

    expect(container.querySelector(".trace-steps-open")).toBeTruthy();
  });

  it("shows how long each finished step took", () => {
    strict(
      <Trace steps={steps} state="done" startedAt={t0} endedAt={t0 + 2300} />,
    );

    expect(screen.getByText("0.8s")).toBeTruthy(); // understanding → gathering
    expect(screen.getByText("1.5s")).toBeTruthy(); // gathering → closed
    expect(screen.getByText(/ in 2 s$/)).toBeTruthy(); // the whole turn
  });

  it("says whom a Developer's turn was for, and a long one in minutes", () => {
    strict(
      <Trace
        steps={steps}
        state="done"
        startedAt={t0}
        endedAt={t0 + 72_000}
        audience="dev"
        language="Deutsch"
      />,
    );

    expect(
      screen.getByText("Answered for a Developer in 1 min 12 s"),
    ).toBeTruthy();
    expect(screen.getByText("Deutsch")).toBeTruthy();
  });

  it("offers nothing to open where no steps are known", () => {
    // A shared page is sent none, and turns older than the column have none:
    // no toggle, and no length either, which would be made up.
    strict(
      <Trace
        steps={[]}
        state="done"
        startedAt={t0}
        endedAt={t0}
        live={false}
      />,
    );

    expect(screen.getByText("Answered for an Analyst")).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("never says a turn waiting for a choice was answered", () => {
    strict(
      <Trace
        steps={steps}
        state="waiting"
        startedAt={t0}
        endedAt={t0 + 2300}
      />,
    );

    // Announced, for the reader who does not see the card under it.
    expect(screen.getByText("Waiting for a choice")).toBeTruthy();
    expect(screen.getByText("Searched for an Analyst in 2 s")).toBeTruthy();
    expect(screen.queryByText(/Answered/)).toBeNull();
  });

  it("stops saying it waits once the choice has been made", () => {
    strict(
      <Trace
        steps={steps}
        state="decided"
        startedAt={t0}
        endedAt={t0 + 2300}
      />,
    );

    expect(screen.getByText("Asked back, choice made")).toBeTruthy();
    expect(screen.queryByText("Waiting for a choice")).toBeNull();
  });

  it("announces nothing for a turn read back out of the record", () => {
    // A record is not something happening. A thread of ten stored turns would
    // otherwise be ten live regions announcing themselves as the page loads.
    const { container } = strict(
      <Trace
        steps={steps}
        state="done"
        startedAt={t0}
        endedAt={t0 + 2300}
        live={false}
      />,
    );

    expect(screen.queryByRole("status")).toBeNull();
    expect(
      container.querySelector(".trace")?.getAttribute("aria-live"),
    ).toBeNull();
    // Still there to read, still rolled up on its closing row.
    expect(screen.getByText("Answered for an Analyst in 2 s")).toBeTruthy();
  });
});
