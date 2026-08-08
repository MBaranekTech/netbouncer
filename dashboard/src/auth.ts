// netbouncer-api authenticates with a static per-service bearer token
// (API_AUTH_TOKENS on the API side). The operator pastes the dashboard token
// on the login screen; there is no login endpoint. The constant below is the
// localStorage key the token is stored under, not a secret value.
const STORAGE_KEY = "netbouncer_dashboard_token";

export const getToken = (): string | null => localStorage.getItem(STORAGE_KEY);
export const setToken = (t: string): void => localStorage.setItem(STORAGE_KEY, t);
export const clearToken = (): void => localStorage.removeItem(STORAGE_KEY);
