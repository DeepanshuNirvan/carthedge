import { create } from 'zustand';
import { persist } from 'zustand/middleware';
import type { Person, Session } from '@/api/types';

// Access token lives in memory only; refresh token + identity persist.
type AuthState = {
  accessToken: string | null;
  refreshToken: string | null;
  businessId: string | null;
  businessCode: string | null;
  businessName: string | null;
  trialEndsAt: string | null;
  /** who is signed in; null on a login from before team logins, which was always the owner's */
  person: Person | null;
  /** why the last login ended, for the login screen: "used on another device", "paused" */
  notice: string | null;
  setSession: (s: Session) => void;
  setTokens: (access: string, refresh: string) => void;
  setPerson: (p: Person) => void;
  clear: (notice?: string) => void;
};

const nobody = {
  accessToken: null,
  refreshToken: null,
  businessId: null,
  businessCode: null,
  businessName: null,
  trialEndsAt: null,
  person: null,
};

const storageKey = 'carthedge-auth';

export const useAuth = create<AuthState>()(
  persist(
    (set, get) => ({
      ...nobody,
      notice: null,
      setSession: (s) =>
        set({
          accessToken: s.accessToken,
          refreshToken: s.refreshToken,
          businessId: s.businessId,
          businessCode: s.businessCode,
          businessName: s.businessName,
          trialEndsAt: s.trialEndsAt ?? null,
          person: s.person,
          notice: null,
        }),
      setTokens: (accessToken, refreshToken) => set({ accessToken, refreshToken }),
      setPerson: (person) => {
        if (JSON.stringify(person) !== JSON.stringify(get().person)) set({ person });
      },
      // several requests can hear about the same sign-out: the first reason stays
      clear: (notice) => set({ ...nobody, notice: notice ?? get().notice }),
    }),
    {
      name: storageKey,
      partialize: (s) => ({
        refreshToken: s.refreshToken,
        businessId: s.businessId,
        businessCode: s.businessCode,
        businessName: s.businessName,
        trialEndsAt: s.trialEndsAt,
        person: s.person,
        notice: s.notice,
      }),
    },
  ),
);

type Saved = Pick<AuthState, 'refreshToken' | 'businessId' | 'businessCode' | 'businessName' | 'trialEndsAt' | 'person' | 'notice'>;

/** Who is signed in and what they may see, as one value to compare. */
export const loginOf = ({ businessId, person: p }: Pick<AuthState, 'businessId' | 'person'>) =>
  JSON.stringify([businessId, p && p.role !== 'owner' ? [p.id, p.role, p.perms, p.hidePhones] : 'owner']);

/**
 * Takes over the login another tab of this browser saved since `used`: tabs
 * share one login, and whichever renews it (or signs in anew) does it for all.
 */
export function adoptSaved(used: string | null): boolean {
  let saved: Saved | undefined;
  try {
    saved = JSON.parse(localStorage.getItem(storageKey) ?? 'null')?.state;
  } catch {
    return false;
  }
  if (!saved?.refreshToken || saved.refreshToken === used) return false;
  const now = useAuth.getState();
  // someone else's access token must not outlive their login in this tab
  useAuth.setState({ ...saved, accessToken: loginOf(saved) === loginOf(now) ? now.accessToken : null });
  return true;
}

// signed out in one tab means signed out in every tab of this browser, and a
// login made in one is the login of them all
window.addEventListener('storage', (e) => {
  if (e.key !== storageKey) return;
  const { refreshToken, clear } = useAuth.getState();
  if (adoptSaved(refreshToken) || !refreshToken) return;
  const saved = JSON.parse(e.newValue ?? 'null')?.state as Saved | undefined;
  if (!saved?.refreshToken) clear(saved?.notice ?? undefined);
});
