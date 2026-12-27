import { adoptSaved, useAuth } from '@/store/auth';
import { useAdminAuth } from '@/store/adminAuth';
import { activeSupport, useSupport } from '@/store/support';
import { useUi } from '@/store/ui';
import type { Tokens } from './types';

const base = import.meta.env.VITE_API_BASE_URL || '';

export class ApiError extends Error {
  status: number;
  code?: string;
  /** the whole answer, for the few refusals that carry more than words */
  data?: Record<string, unknown>;
  constructor(status: number, message: string, code?: string, data?: Record<string, unknown>) {
    super(message);
    this.status = status;
    this.code = code;
    this.data = data;
  }
}

type RequestOptions = {
  method?: string;
  body?: unknown;
  formData?: FormData;
  auth?: 'seller' | 'admin' | 'none';
  query?: Record<string, string | number | boolean | undefined>;
};

/** Someone else in the team changed the same thing first; the message says who. */
export const isConflict = (e: unknown): e is ApiError => e instanceof ApiError && e.status === 409 && e.code === 'changed';

/** Nobody answered (no signal, a deploy, too many tries), so this says nothing about what was asked for. */
export const unanswered = (e: unknown) => e instanceof ApiError && (e.status === 0 || e.status === 429 || e.status >= 500);

const unreachable = () => new ApiError(0, 'Could not reach CartHedge. Check your connection and try again.');

function tooMany(seconds: number) {
  if (seconds <= 120) return 'Too many attempts, take a breath and retry in a minute.';
  const wait = seconds < 5400 ? `${Math.ceil(seconds / 60)} minutes` : `${Math.ceil(seconds / 3600)} hours`;
  return `You have reached the limit for now. Try again in ${wait}.`;
}

/** An owner has one phone and one computer signed in; an iPad says it is a Mac, so the app says what it is. */
const device: Record<string, string> =
  /Macintosh/.test(navigator.userAgent) && navigator.maxTouchPoints > 1 ? { 'X-Device': 'phone' } : {};

let refreshing: Promise<boolean> | null = null;

async function refreshSellerToken(): Promise<boolean> {
  refreshing ||= (async () => {
    try {
      for (;;) {
        const { refreshToken, setTokens, clear } = useAuth.getState();
        if (!refreshToken) return false;
        const res = await fetch(`${base}/api/v1/auth/refresh`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', ...device },
          body: JSON.stringify({ refreshToken }),
        });
        if (res.status >= 500 || res.status === 429) throw unreachable();
        if (res.ok) {
          const tokens = (await res.json()) as Tokens;
          setTokens(tokens.accessToken, tokens.refreshToken);
          return true;
        }
        // another tab renewed this login, or signed in anew: go on with that one
        if (adoptSaved(refreshToken)) continue;
        const why = await res.json().catch(() => ({}));
        clear(why.code ? why.error : undefined);
        return false;
      }
    } catch {
      // only the server saying no ends the session: a deploy or a dropped
      // signal must not log the seller out
      throw unreachable();
    } finally {
      refreshing = null;
    }
  })();
  return refreshing;
}

/** One call with the session on it: renews an expired token once, and turns a refusal into an ApiError. */
async function send(path: string, opts: RequestOptions = {}): Promise<Response> {
  const { method = 'GET', body, formData, auth = 'seller', query } = opts;

  let url = base + path;
  if (query) {
    const qs = new URLSearchParams();
    for (const [k, val] of Object.entries(query)) {
      if (val !== undefined && val !== '') qs.set(k, String(val));
    }
    const s = qs.toString();
    if (s) url += `?${s}`;
  }

  let used: string | null = null;
  const doFetch = () => {
    const headers: Record<string, string> = { ...device };
    if (!formData) headers['Content-Type'] = 'application/json';
    if (auth === 'seller') {
      // an admin's read-only support view uses its own short-lived token
      const token = activeSupport()?.accessToken ?? useAuth.getState().accessToken;
      used = token;
      if (token) headers.Authorization = `Bearer ${token}`;
    } else if (auth === 'admin') {
      const token = useAdminAuth.getState().accessToken;
      if (token) headers.Authorization = `Bearer ${token}`;
    }
    return fetch(url, { method, headers, body: formData ?? (body ? JSON.stringify(body) : undefined) }).catch(() => {
      throw unreachable();
    });
  };

  // silent refresh + replay, sellers only (a support view has nothing to refresh)
  const support = auth === 'seller' && !!activeSupport();
  // a page just opened holds no access token: renew it first, not after a refusal
  if (auth === 'seller' && !support && !useAuth.getState().accessToken) await refreshSellerToken();
  let res = await doFetch();
  if (res.status === 401 && auth === 'seller' && !support) {
    // a login renewed while this request was on its way needs no second renewal
    const { accessToken } = useAuth.getState();
    if ((accessToken && accessToken !== used) || (await refreshSellerToken())) res = await doFetch();
  }

  if (!res.ok) {
    // a deploy answers with the proxy's own page, not ours
    let message = res.status >= 500 ? 'CartHedge is not answering right now. Try again in a minute.' : res.statusText;
    let code: string | undefined;
    let data: Record<string, string> | undefined;
    try {
      data = (await res.json()) as Record<string, string>;
      message = data.error || message;
      code = data.code;
    } catch {
      // non-JSON error body
    }
    if (res.status === 401 && auth === 'seller') {
      if (support) useSupport.getState().end();
      else useAuth.getState().clear(code ? message : undefined);
    }
    if (res.status === 401 && auth === 'admin') useAdminAuth.getState().clear();
    if (res.status === 402 && code === 'subscriptionExpired') useUi.getState().setPaywall(true);
    // suspension is not a billing problem: sign out, and login explains it
    if (res.status === 403 && code === 'accountSuspended') useAuth.getState().clear(message);
    if (res.status === 403 && code === 'accountDeleted') useUi.getState().setAccountDeleted(true);
    if (res.status === 403 && code === 'readOnly') message = 'This is a read-only support view.';
    if (res.status === 429 && code !== 'aiAllowanceUsed') message = tooMany(Number(res.headers.get('retry-after')));
    throw new ApiError(res.status, message, code, data);
  }
  return res;
}

export async function request<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  return (await send(path, opts)).json() as Promise<T>;
}

/** A file the API answers with, for the app to work on. */
export const requestBlob = async (path: string, opts: RequestOptions = {}) => (await send(path, opts)).blob();

/** Saves a file the API produces, under the name the server gives it. */
export async function download(path: string, query: RequestOptions['query'], fallbackName: string) {
  const res = await send(path, { query });
  const name = res.headers.get('content-disposition')?.match(/filename="([^"]+)"/)?.[1] ?? fallbackName;
  const a = Object.assign(document.createElement('a'), { href: URL.createObjectURL(await res.blob()), download: name });
  a.click();
  // some phone browsers read the blob after the click returns
  setTimeout(() => URL.revokeObjectURL(a.href), 60_000);
}

export const get = <T>(path: string, query?: RequestOptions['query'], auth?: RequestOptions['auth']) =>
  request<T>(path, { query, auth });
export const post = <T>(path: string, body?: unknown, auth?: RequestOptions['auth']) =>
  request<T>(path, { method: 'POST', body, auth });
export const put = <T>(path: string, body?: unknown, auth?: RequestOptions['auth']) =>
  request<T>(path, { method: 'PUT', body, auth });
export const patch = <T>(path: string, body?: unknown, auth?: RequestOptions['auth']) =>
  request<T>(path, { method: 'PATCH', body, auth });
export const del = <T>(path: string, auth?: RequestOptions['auth']) =>
  request<T>(path, { method: 'DELETE', auth });
