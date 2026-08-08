import { Reason } from "./api";

export const fmtDate = (iso: string | undefined): string => {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleString();
};

// Human note from the free-form reason JSON.
export const reasonNote = (reason: Reason | undefined): string => {
  if (!reason || Object.keys(reason).length === 0) return "—";
  if (typeof reason.note === "string" && reason.note) return reason.note;
  return JSON.stringify(reason);
};

// Remaining time until a block expires, e.g. "3h 12m" / "expired".
export const untilLabel = (blockTo: string): string => {
  const ms = new Date(blockTo).getTime() - Date.now();
  if (Number.isNaN(ms)) return "—";
  if (ms <= 0) return "expired";
  const s = Math.floor(ms / 1000);
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m ${s % 60}s`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`;
  return `${Math.floor(s / 86400)}d ${Math.floor((s % 86400) / 3600)}h`;
};
