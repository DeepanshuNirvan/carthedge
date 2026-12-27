import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useAuth } from '@/store/auth';
import { activeSupport, useSupport } from '@/store/support';
import { del, get, post, put } from './http';
import type { ActivityLine, Member, MemberInput, Perm, Person, Team } from './types';

/** What a login may open. The API refuses the rest anyway; this only keeps it off the screen. */
export function accessOf(person: Person | null) {
  const owner = !person || person.role === 'owner';
  const admin = owner || person.role === 'admin';
  return {
    owner,
    admin,
    /** true with any one of these switches */
    can: (...need: Perm[]) => admin || need.some((p) => person.perms.includes(p)),
    /** a CA's login looks and never changes anything */
    edits: person?.role !== 'accountant',
  };
}

export type Access = ReturnType<typeof accessOf>;

/** The signed-in person's access; an admin's support view sees the shop as its owner does. */
export function useAccess() {
  const person = useAuth((s) => s.person);
  const support = useSupport((s) => s.session);
  return accessOf(support ? null : person);
}

/** Keeps that person current: the owner may change a helper's switches while they work. */
export const useMe = () =>
  useQuery({
    queryKey: ['me'],
    queryFn: async () => {
      const me = await get<Person>('/api/v1/me');
      if (!activeSupport()) useAuth.getState().setPerson(me);
      return me;
    },
  });

export const useTeam = (enabled = true) =>
  useQuery({ queryKey: ['team'], queryFn: () => get<Team>('/api/v1/team'), enabled });

export function useTeamMutations() {
  const qc = useQueryClient();
  // a refusal is often news too ("someone else just used the last login")
  const onSettled = () => {
    qc.invalidateQueries({ queryKey: ['team'] });
    qc.invalidateQueries({ queryKey: ['activity'] });
  };
  return {
    add: useMutation({
      mutationFn: (input: MemberInput) => post<{ member: Member; link: string }>('/api/v1/team', input),
      onSettled,
    }),
    update: useMutation({
      mutationFn: ({ id, input }: { id: string; input: MemberInput }) =>
        put<Member>(`/api/v1/team/${id}`, input),
      onSettled,
    }),
    pause: useMutation({
      mutationFn: ({ id, paused }: { id: string; paused: boolean }) =>
        post<Member>(`/api/v1/team/${id}/pause`, { paused }),
      onSettled,
    }),
    newLink: useMutation({
      mutationFn: (id: string) => post<{ member: Member; link: string }>(`/api/v1/team/${id}/link`),
      onSettled,
    }),
    setPassword: useMutation({
      mutationFn: ({ id, password }: { id: string; password: string }) =>
        put<{ member: Member }>(`/api/v1/team/${id}/password`, { password }),
      onSettled,
    }),
    remove: useMutation({
      mutationFn: (id: string) => del<{ ok: boolean }>(`/api/v1/team/${id}`),
      onSettled,
    }),
  };
}

export type ActivityFilters = { kind?: string; person?: string; from?: string; to?: string };

/** The log, newest first. Each page hangs on the last line shown, so nothing repeats while new lines arrive. */
export function useActivity(filters: ActivityFilters) {
  const q = useInfiniteQuery({
    queryKey: ['activity', filters],
    initialPageParam: 0,
    queryFn: ({ pageParam }) =>
      get<{ activity: ActivityLine[]; more: boolean }>('/api/v1/activity', {
        ...filters,
        before: pageParam || undefined,
        limit: 50,
      }),
    getNextPageParam: (last) => (last.more ? last.activity[last.activity.length - 1].id : undefined),
  });
  return {
    data: q.data?.pages.flatMap((p) => p.activity),
    isLoading: q.isLoading,
    hasMore: q.hasNextPage,
    loadingMore: q.isFetchingNextPage,
    moreFailed: q.isFetchNextPageError,
    loadMore: () => void q.fetchNextPage(),
  };
}
