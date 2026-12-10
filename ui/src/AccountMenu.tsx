import { useState } from "react";
import { plainEntry } from "./ThreadMenu";
import { useMenuDismiss } from "./useMenuDismiss";

/**
 * The rail's foot, ../loom's account row: a disc with the reader's initials,
 * the address and the role, and an up-down chevron because the menu opens
 * upwards. The whole row is the trigger. The menu holds Log out alone: rongo
 * has no settings and no UI language to offer beside it.
 */
export function AccountRow({
  email,
  admin,
  onLogout,
}: {
  email: string;
  admin: boolean;
  onLogout: () => void;
}) {
  const [open, setOpen] = useState(false);
  useMenuDismiss(open, () => setOpen(false));
  return (
    <div className="relative shrink-0 border-t border-border px-3 pt-2 pb-2.5">
      <button
        type="button"
        aria-label="Account menu"
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        className={
          "flex w-full items-center gap-2.5 rounded-md p-1.5 text-sm transition-colors hover:bg-rail-hover " +
          (open ? "bg-rail-hover" : "")
        }
      >
        <span
          aria-hidden="true"
          className="grid h-8 w-8 shrink-0 place-items-center rounded-full bg-[#bbbaaf] text-[13px] font-semibold text-[#1d1d1b]"
        >
          {initialsFor(email)}
        </span>
        <span className="min-w-0 flex-1 text-left">
          <span className="block truncate text-rail">{email}</span>
          <span className="block truncate text-xs text-rail-label">
            {admin ? "Admin" : "Member"}
          </span>
        </span>
        <UpDownChevron />
      </button>
      {open && (
        <div
          role="menu"
          aria-label="Account"
          className="absolute right-3 bottom-full left-3 z-30 mb-2 overflow-hidden rounded-ui border border-elevated-border bg-elevated py-1 shadow-menu"
        >
          <button
            type="button"
            role="menuitem"
            className={plainEntry + " items-center"}
            onClick={() => {
              setOpen(false);
              onLogout();
            }}
          >
            <LogoutIcon />
            Log out
          </button>
        </div>
      )}
    </div>
  );
}

/**
 * Up to two letters from the address's local part, split where a name is
 * usually split. "?" for the empty address the session gate falls back to
 * when /api/me could not be reached.
 */
export function initialsFor(email: string): string {
  // `?? ""`: /api/me is read as JSON, not checked field by field.
  const local = (email ?? "").split("@")[0].trim();
  if (local === "") return "?";
  return local
    .split(/[._\-+\s]+/)
    .filter(Boolean)
    .slice(0, 2)
    .map((part) => part[0].toUpperCase())
    .join("");
}

// loom's AccountChevron: up and down, since a single down would point away
// from where the menu opens.
function UpDownChevron() {
  return (
    <svg
      className="h-4 w-4 shrink-0 text-rail-label"
      viewBox="0 0 24 24"
      aria-hidden="true"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <path d="M8 9.5l4-4 4 4" />
      <path d="M8 14.5l4 4 4-4" />
    </svg>
  );
}

// loom's LogoutMenuIcon: the icon font carries no door.
function LogoutIcon() {
  return (
    <span
      aria-hidden="true"
      className="grid h-[21px] w-[21px] shrink-0 place-items-center"
    >
      <svg className="h-[19px] w-[19px]" viewBox="0 0 24 24" fill="none">
        <path
          d="M14 7V5.5C14 4.7 13.3 4 12.5 4H6C5.2 4 4.5 4.7 4.5 5.5v13c0 .8.7 1.5 1.5 1.5h6.5c.8 0 1.5-.7 1.5-1.5V17"
          stroke="currentColor"
          strokeWidth="1.8"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
        <path
          d="M10 12h10m0 0-3-3m3 3-3 3"
          stroke="currentColor"
          strokeWidth="1.8"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </svg>
    </span>
  );
}
