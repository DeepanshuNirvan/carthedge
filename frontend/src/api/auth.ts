import { get, post, put, request, download } from './http';
import { disablePush, syncPush } from './push';
import type { Invite, RegisterInput, Session, ShopChoice, StoreCodeStatus, Tokens } from './types';
import { useAuth } from '@/store/auth';

/** Live check for the seller's public store link. Advisory only — the API
 *  re-validates and re-checks at registration, so this can never be the gate. */
export const checkStoreCode = (code: string, city?: string) =>
  get<StoreCodeStatus>('/api/v1/auth/store-code', { code, city: city ?? '' }, 'none');

const signedIn = (session: Session) => useAuth.getState().setSession(session);

/**
 * Signs in by email, or by mobile number (helpers have no email here). A number
 * that opens several shops answers with them; `pick` is the one chosen.
 */
export async function login(who: string, password: string, pick?: string): Promise<ShopChoice[] | null> {
  const res = await post<Session | { choose: ShopChoice[] }>('/api/v1/auth/login', { email: who, password, pick }, 'none');
  if ('choose' in res) return res.choose;
  signedIn(res);
  return null;
}

/** Whose login a link from the owner opens. */
export const invite = (token: string) => get<Invite>('/api/v1/join', { token }, 'none');

/** First use of that link: the helper's own number, and a password they choose. */
export const join = async (token: string, mobile: string, password: string) =>
  signedIn(await post<Session>('/api/v1/join', { token, mobile, password }, 'none'));

// Seller mobile verification. The trial is only issued against a number that
// answered an OTP, which is what stops one person farming trials.
export const sendSignupOtp = (phone: string, email?: string) =>
  post<{ ok: boolean }>('/api/v1/auth/signup/otp', { phone, email }, 'none');

export const verifySignupOtp = (phone: string, code: string) =>
  post<{ phoneToken: string }>('/api/v1/auth/signup/otp/verify', { phone, code }, 'none');

export async function register(input: RegisterInput) {
  const session = await post<Session>('/api/v1/auth/register', input, 'none');
  signedIn(session);
  return session;
}

export async function logout() {
  // alerts name buyers: a signed-out phone must not go on showing them
  await disablePush().catch(() => {});
  const { refreshToken, clear } = useAuth.getState();
  if (refreshToken) await post('/api/v1/auth/logout', { refreshToken }, 'none').catch(() => {});
  clear();
}

export const forgotPassword = (email: string) =>
  post<{ ok: boolean }>('/api/v1/auth/forgot-password', { email }, 'none');

export const resetPassword = (token: string, password: string) =>
  post<{ ok: boolean }>('/api/v1/auth/reset-password', { token, password }, 'none');

/** New password; every other device is signed out and this one keeps going. */
export async function changePassword(currentPassword: string, newPassword: string) {
  const t = await put<Tokens>('/api/v1/auth/password', { currentPassword, newPassword });
  useAuth.getState().setTokens(t.accessToken, t.refreshToken);
  await syncPush().catch(() => {});
}

export async function signOutOtherDevices() {
  const t = await post<Tokens>('/api/v1/auth/sessions/revoke');
  useAuth.getState().setTokens(t.accessToken, t.refreshToken);
  await syncPush().catch(() => {});
}

/** Downloads everything the seller keeps in CartHedge as one JSON file. */
export const downloadExport = () => download('/api/v1/account/export', undefined, 'carthedge-export.json');

export const deleteAccount = (password: string, confirm: string) =>
  request<{ ok: boolean }>('/api/v1/account/delete', { method: 'POST', body: { password, confirm } });

export const restoreAccount = () => post<{ ok: boolean }>('/api/v1/account/restore');
