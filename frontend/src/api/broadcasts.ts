import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { del, get, post } from './http';
import { PAGE_SIZE, usePaged } from './paged';
import type { Broadcast, BroadcastAudience } from './types';

export const useBroadcasts = () =>
  usePaged(['broadcasts'], (page) =>
    get<{ broadcasts: Broadcast[] }>('/api/v1/broadcasts', { page, limit: PAGE_SIZE }).then((d) => d.broadcasts),
    true,
    // a drop going out counts up on screen
    (rows) => (rows.some((b) => b.status === 'sending') ? 3000 : false),
  );

export const useBroadcastAudience = () =>
  useQuery({
    queryKey: ['broadcastAudience'],
    queryFn: () => get<BroadcastAudience>('/api/v1/broadcasts/audience'),
  });

export function useBroadcastMutations() {
  const qc = useQueryClient();
  const invalidate = () => {
    qc.invalidateQueries({ queryKey: ['broadcasts'] });
    qc.invalidateQueries({ queryKey: ['broadcastAudience'] }); // messages left
    qc.invalidateQueries({ queryKey: ['subscription'] });
  };
  return {
    create: useMutation({
      mutationFn: (input: { name: string; message: string; segment: string; scheduledAt?: string }) =>
        post<Broadcast>('/api/v1/broadcasts', input),
      onSuccess: invalidate,
    }),
    send: useMutation({
      mutationFn: (id: string) => post<{ ok: boolean; status: string }>(`/api/v1/broadcasts/${id}/send`),
      onSuccess: invalidate,
    }),
    remove: useMutation({
      mutationFn: (id: string) => del<{ ok: boolean }>(`/api/v1/broadcasts/${id}`),
      onSuccess: invalidate,
    }),
    acceptTerms: useMutation({
      mutationFn: () => post<BroadcastAudience>('/api/v1/broadcasts/terms'),
      onSuccess: (audience) => qc.setQueryData(['broadcastAudience'], audience),
    }),
  };
}
