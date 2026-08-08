import axios from "axios";
import { clearToken, getToken } from "./auth";

// Typed client for the netbouncer-api /v1 contract (see ../netbouncer-api/api/openapi.yaml, v0.4.0).
export const api = axios.create({ baseURL: "/v1" });

api.interceptors.request.use((config) => {
  const token = getToken();
  if (token) {
    config.headers = config.headers ?? {};
    (config.headers as Record<string, string>).Authorization = `Bearer ${token}`;
  }
  return config;
});

api.interceptors.response.use(
  (r) => r,
  (err) => {
    if (err?.response?.status === 401) {
      clearToken();
      if (window.location.pathname !== "/login") {
        window.location.assign("/login");
      }
    }
    return Promise.reject(err);
  }
);

// Row state in block_log: unblocking writes a new row with action=unblocked.
export type Action = "blocked" | "unblocked";
// dashboard = manual; scoring = automatic (kill-switch subject).
export type Source = "dashboard" | "scoring";
// Range sources live in blocked_ranges, not block_log: feeds (spamhaus_drop,
// automatic — kill-switch subject) and manual dashboard ranges.
export type RangeSource = "spamhaus_drop" | "dashboard";

export type Reason = Record<string, unknown>;

export type BlockEntry = {
  value: string;
  action: Action;
  source: Source;
  block_from: string;
  block_to: string;
  reason?: Reason;
  created_at: string;
  // Derived: latest row has action=blocked and now() is inside the window.
  active: boolean;
};

export type BlockUpsert = {
  value: string;
  action?: Action; // optional; the API defaults to "blocked"
  source: Source;
  block_from?: string;
  block_to?: string;
  reason?: Reason;
};

export type AllowEntry = {
  value: string;
  reason?: Reason;
  created_at: string;
  deleted: boolean;
};

export type KillSwitch = {
  enabled: boolean;
  changed_at: string;
};

// One blocked_ranges row — a CIDR range blocked by a feed or manually from
// the dashboard. Manual ranges have no expiry window: they stay blocked
// until unblocked (DELETE), and only dashboard-sourced ranges can be
// unblocked — feed ranges would be re-listed by the next sync.
export type RangeEntry = {
  cidr: string;
  source: RangeSource;
  reason?: Reason; // Spamhaus DROP: { sblid, rir }; manual: { note }
  created_at: string;
  deleted: boolean; // true = delisted (feed) / unblocked (manual)
  active: boolean;
};

export type RangeUpsert = {
  cidr: string; // the API normalizes to the masked network address
  reason?: Reason;
};

export type FeedStatus = {
  feed: string;
  last_sync_at?: string;
  last_success_at?: string;
  last_error?: string;
  records: number;
  added: number;
  removed: number;
  skipped: boolean; // last sync skipped (kill switch engaged)
  copyright?: string; // Spamhaus credit — must be displayed with the data
};

export type Decision = "allow" | "block" | "none";

export type IPStatus = {
  ip: string;
  decision: Decision;
  matched_rule?: BlockEntry; // exact block_log match (wins over ranges)
  matched_range?: RangeEntry; // CIDR containment match (longest prefix)
};

export type ListBlocksParams = {
  source?: Source;
  action?: Action;
  active?: boolean;
  q?: string;
  limit?: number;
  offset?: number;
};

export type ListRangesParams = {
  source?: RangeSource;
  active?: boolean;
  q?: string;
  limit?: number;
  offset?: number;
};

// CIDR values contain "/" — path segments must be URL-encoded ("/" -> "%2F").
const enc = encodeURIComponent;

export const listBlocks = async (
  params: ListBlocksParams
): Promise<{ items: BlockEntry[]; total: number }> => {
  const { data } = await api.get("/blocks", { params });
  return { items: data.items ?? [], total: data.total ?? 0 };
};

export const getBlock = async (value: string): Promise<BlockEntry> =>
  (await api.get(`/blocks/${enc(value)}`)).data;

export const upsertBlock = async (body: BlockUpsert): Promise<BlockEntry> =>
  (await api.post("/blocks", body)).data;

export const deleteBlock = async (value: string, reason?: string): Promise<void> => {
  await api.delete(`/blocks/${enc(value)}`, { params: reason ? { reason } : undefined });
};

export const getBlockHistory = async (value: string): Promise<BlockEntry[]> =>
  (await api.get(`/blocks/${enc(value)}/history`)).data ?? [];

export const listRanges = async (
  params: ListRangesParams
): Promise<{ items: RangeEntry[]; total: number }> => {
  const { data } = await api.get("/ranges", { params });
  return { items: data.items ?? [], total: data.total ?? 0 };
};

// Manual range block — the API stores it with source=dashboard and rejects
// ranges broader than /8 (IPv4) or /19 (IPv6).
export const blockRange = async (body: RangeUpsert): Promise<RangeEntry> =>
  (await api.post("/ranges", body)).data;

// Unblock a manual range. Feed-managed ranges are refused by the API (400) —
// the next sync would re-list them; whitelist an IP to exempt it instead.
export const deleteRange = async (cidr: string): Promise<void> => {
  await api.delete(`/ranges/${enc(cidr)}`);
};

export const getRangeHistory = async (cidr: string): Promise<RangeEntry[]> =>
  (await api.get(`/ranges/${enc(cidr)}/history`)).data ?? [];

export const listFeeds = async (): Promise<FeedStatus[]> =>
  (await api.get("/feeds")).data ?? [];

// Synchronous on the API side: resolves once the feed is downloaded and applied.
export const syncFeed = async (feed: string): Promise<void> => {
  await api.post(`/feeds/${enc(feed)}/sync`);
};

// The 403 explainer: which rule (exact or range) blocks this IP right now.
export const getIpStatus = async (ip: string): Promise<IPStatus> =>
  (await api.get(`/ip/${enc(ip)}/status`)).data;

export const listAllowlist = async (): Promise<AllowEntry[]> =>
  (await api.get("/whitelist")).data ?? [];

// POST is an upsert: re-posting an existing value updates its reason.
export const addAllow = async (body: { value: string; reason?: Reason }): Promise<AllowEntry> =>
  (await api.post("/whitelist", body)).data;

export const deleteAllow = async (value: string): Promise<void> => {
  await api.delete(`/whitelist/${enc(value)}`);
};

export const getKillSwitch = async (): Promise<KillSwitch> =>
  (await api.get("/killswitch")).data;

export const setKillSwitch = async (body: { enabled: boolean; reason?: string }): Promise<KillSwitch> =>
  (await api.put("/killswitch", body)).data;

// Light authenticated endpoint used to validate a pasted token at login.
export const getVersion = async (token: string): Promise<number> =>
  (
    await axios.get("/v1/version", {
      headers: { Authorization: `Bearer ${token}` },
    })
  ).data.version;

export const apiErrorMessage = (err: unknown): string => {
  if (axios.isAxiosError(err)) {
    return err.response?.data?.error ?? err.message;
  }
  return String(err);
};
