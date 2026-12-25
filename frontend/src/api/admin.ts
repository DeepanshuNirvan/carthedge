import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { get, patch, post, put } from './http';
import { PAGE_SIZE, usePaged } from './paged';
import type {
  AdminBusinessDetail,
  AdminBusinessRow,
  AdminOverview,
  AdminPayment,
  AdminSession,
  AiUsage,
  Capability,
  ContactMessage,
  Plan,
  PlanRequest,
  SiteSettings,
  SupportSession,
} from './types';
import { useAdminAuth } from '@/store/adminAuth';

export async function adminLogin(email: string, password: string) {
  const session = await post<AdminSession>('/api/v1/admin/login', { email, password }, 'none');
  useAdminAuth.getState().setSession(session);
  return session;
}

// a new password signs out every other admin session; this one keeps going on the fresh token
export async function adminChangePassword(currentPassword: string, newPassword: string) {
  const res = await put<{ ok: boolean; accessToken?: string }>('/api/v1/admin/password', { currentPassword, newPassword }, 'admin');
  if (res.accessToken) useAdminAuth.setState({ accessToken: res.accessToken });
  return res;
}

export const useAdminOverview = () =>
  useQuery({
    queryKey: ['admin', 'overview'],
    queryFn: () => get<AdminOverview>('/api/v1/admin/overview', undefined, 'admin'),
  });

export const useAdminBusinesses = (filters: { search?: string; status?: string; page?: number } = {}) =>
  useQuery({
    queryKey: ['admin', 'businesses', filters],
    queryFn: () =>
      get<{ businesses: AdminBusinessRow[]; total: number }>('/api/v1/admin/businesses', { ...filters }, 'admin'),
    // typing or paging keeps the old rows until the new ones arrive
    placeholderData: keepPreviousData,
  });

export const useAdminBusiness = (id: string | undefined) =>
  useQuery({
    queryKey: ['admin', 'businesses', id],
    queryFn: () => get<AdminBusinessDetail>(`/api/v1/admin/businesses/${id}`, undefined, 'admin'),
    enabled: !!id,
  });

/** One change shows on several screens: the overview counts, the lists and the plans' subscriber counts. */
function useRefreshAdmin() {
  const qc = useQueryClient();
  return () => qc.invalidateQueries({ queryKey: ['admin'] });
}

export function useAdminBusinessMutations() {
  const invalidate = useRefreshAdmin();
  return {
    setStatus: useMutation({
      mutationFn: ({ id, status }: { id: string; status: 'active' | 'suspended' }) =>
        patch<{ ok: boolean }>(`/api/v1/admin/businesses/${id}/status`, { status }, 'admin'),
      onSuccess: invalidate,
    }),
    assignPlan: useMutation({
      mutationFn: ({
        id,
        planCode,
        customPrice,
        extendDays,
      }: {
        id: string;
        planCode: string;
        customPrice?: number;
        extendDays: number;
      }) =>
        post<{ ok: boolean }>(`/api/v1/admin/businesses/${id}/plan`, { planCode, customPrice, extendDays }, 'admin'),
      onSuccess: invalidate,
    }),
  };
}

// the response also carries the capability vocabulary the editor picks from,
// so the entitlement list stays defined in one place — the Go API
export const useAdminPlans = () =>
  useQuery({
    queryKey: ['admin', 'plans'],
    queryFn: () => get<{ plans: Plan[]; capabilities: Capability[] }>('/api/v1/admin/plans', undefined, 'admin'),
  });

export function useAdminPlanMutations() {
  const invalidate = useRefreshAdmin();
  return {
    create: useMutation({
      mutationFn: (input: Partial<Plan>) => post<{ ok: boolean }>('/api/v1/admin/plans', input, 'admin'),
      onSuccess: invalidate,
    }),
    update: useMutation({
      mutationFn: ({ id, input }: { id: string; input: Partial<Plan> }) =>
        put<{ ok: boolean }>(`/api/v1/admin/plans/${id}`, input, 'admin'),
      onSuccess: invalidate,
    }),
  };
}

export const useAdminPlanRequests = (status: string, enabled: boolean) =>
  usePaged(
    ['admin', 'planRequests', status],
    (page) =>
      get<{ requests: PlanRequest[] }>('/api/v1/admin/plan-requests', { status, page, limit: PAGE_SIZE }, 'admin').then(
        (d) => d.requests ?? [],
      ),
    enabled,
  );

export function useUpdatePlanRequest() {
  const invalidate = useRefreshAdmin();
  return useMutation({
    mutationFn: ({ id, status, adminNote }: { id: string; status: string; adminNote: string }) =>
      patch<{ ok: boolean }>(`/api/v1/admin/plan-requests/${id}`, { status, adminNote }, 'admin'),
    onSuccess: invalidate,
  });
}

export const useAdminEnquiries = (status: string, enabled: boolean) =>
  usePaged(
    ['admin', 'enquiries', status],
    (page) =>
      get<{ messages: ContactMessage[] }>('/api/v1/admin/enquiries', { status, page, limit: PAGE_SIZE }, 'admin').then(
        (d) => d.messages ?? [],
      ),
    enabled,
  );

export function useUpdateEnquiry() {
  const invalidate = useRefreshAdmin();
  return useMutation({
    mutationFn: ({ id, status, adminNote }: { id: string; status: string; adminNote: string }) =>
      patch<{ ok: boolean }>(`/api/v1/admin/enquiries/${id}`, { status, adminNote }, 'admin'),
    onSuccess: invalidate,
  });
}

export const useAdminPayments = () =>
  usePaged(['admin', 'payments'], (page) =>
    get<{ payments: AdminPayment[] }>('/api/v1/admin/payments', { page, limit: PAGE_SIZE }, 'admin').then((d) => d.payments ?? []),
  );

export const useAdminSettings = () =>
  useQuery({
    queryKey: ['admin', 'settings'],
    queryFn: () => get<SiteSettings>('/api/v1/admin/settings', undefined, 'admin'),
  });

export function useUpdateSettings() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (settings: Partial<SiteSettings>) =>
      put<{ ok: boolean }>('/api/v1/admin/settings', settings, 'admin'),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['admin', 'settings'] });
      qc.invalidateQueries({ queryKey: ['site'] });
    },
  });
}

export const useAdminAiUsage = (days = 30) =>
  useQuery({
    queryKey: ['admin', 'aiUsage', days],
    queryFn: () => get<AiUsage>('/api/v1/admin/ai-usage', { days }, 'admin'),
  });

/** Opens a read-only seller session for support (30 minutes, audited). */
export const impersonate = (businessId: string) =>
  post<SupportSession>(`/api/v1/admin/businesses/${businessId}/impersonate`, undefined, 'admin');
