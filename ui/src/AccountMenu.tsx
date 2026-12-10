import { useState } from "react";
import { plainEntry } from "./ThreadMenu";
import { useMenuDismiss } from "./useMenuDismiss";

/**
 * The rail's foot, ../loom's account row: a disc with the reader's initials,
 * the address and loom's "Unlimited Plan", and an up-down chevron because the menu opens
 * upwards. The whole row is the trigger. The menu holds Log out alone: rongo
 * has no settings and no UI language to offer beside it.
 *
 * The index status sits in the menu, over Log out: it is not worth a place
 * on the rail that is always in sight. An index with errors is the one case
 * that shows without opening anything, as an ochre dot on the disc, ochre
 * being "your move".
 *
 * No role under the address: behind OpenShift's oauth-proxy, which sends no
 * groups, every reader is admin, so Admin there said nothing.
 */
export function AccountRow({
  email,
  index = null,
  onLogout,
}: {
  email: string;
  /** null when there is no repo list for a status to speak about. */
  index?: { ok: boolean; when: string } | null;
  onLogout: () => void;
}) {
  const [open, setOpen] = useState(false);
  useMenuDismiss(open, () => setOpen(false));
  const failing = index !== null && !index.ok;
  return (
    <div className="relative shrink-0 border-t border-border px-3 pt-2 pb-2.5">
      <button
        type="button"
        aria-label={failing ? "Account menu, index has errors" : "Account menu"}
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
          className="relative grid h-8 w-8 shrink-0 place-items-center rounded-full bg-[#bbbaaf] text-[13px] font-semibold text-[#1d1d1b]"
        >
          {initialsFor(email)}
          {failing && (
            <span className="absolute -top-0.5 -right-0.5 h-2.5 w-2.5 rounded-full bg-ochre ring-2 ring-panel" />
          )}
        </span>
        <span className="min-w-0 flex-1 text-left">
          <span className="block truncate text-rail">{email}</span>
          <span className="block truncate text-xs text-rail-label">
            Unlimited Plan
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
          {index !== null && (
            <>
              {/* A status, not an entry: nothing to pick, so no menuitem. */}
              <div className="mx-1 flex items-center gap-2.5 px-3 py-1.5 text-[13px] text-muted">
                <span
                  aria-hidden="true"
                  className="grid h-[21px] w-[21px] shrink-0 place-items-center"
                >
                  <span
                    className={
                      "h-[7px] w-[7px] rounded-full " +
                      (index.ok ? "bg-online" : "bg-ochre")
                    }
                  />
                </span>
                {index.ok ? "Index current" : "Index has errors"} · {index.when}
              </div>
              <div
                role="separator"
                className="mx-3.5 my-1 h-px bg-elevated-border"
              />
            </>
          )}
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
 *
 * On the cluster the address is oauth-proxy's synthetic
 * <username>@cluster.local, and the usernames there are the person's
 * initials already (sjh): taken whole, up to three letters.
 */
export function initialsFor(email: string): string {
  // `?? ""`: /api/me is read as JSON, not checked field by field.
  const [head, domain = ""] = (email ?? "").split("@");
  const local = head.trim();
  if (local === "") return "?";
  if (domain.trim().toLowerCase() === "cluster.local")
    return local.slice(0, 3).toUpperCase();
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
