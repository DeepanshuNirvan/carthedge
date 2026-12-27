import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { get, patch, post } from './http';
import { PAGE_SIZE, usePaged } from './paged';
import type { AbandonedCheckout, Address, Order, OrderBoard, OrderCreateInput, OrderStatus } from './types';

type OrderFilters = { status?: string; search?: string; payment?: string; risk?: boolean; customer?: string; page?: number; limit?: number };

export const useOrders = (filters: OrderFilters = {}, enabled = true) =>
  useQuery({
    queryKey: ['orders', filters],
    queryFn: () => get<{ orders: Order[] }>('/api/v1/orders', { ...filters }),
    select: (d) => d.orders,
    enabled,
  });

/** The list view: every order that matches, a page at a time. */
export const useOrderList = (filters: Omit<OrderFilters, 'page' | 'limit'>, enabled: boolean) =>
  usePaged(
    ['orders', 'list', filters],
    (page) => get<{ orders: Order[] }>('/api/v1/orders', { ...filters, page, limit: PAGE_SIZE }).then((d) => d.orders),
    enabled,
  );

export const useOrderBoard = () =>
  useQuery({
    queryKey: ['orders', 'board'],
    queryFn: () => get<OrderBoard>('/api/v1/orders/board'),
    refetchInterval: 30_000,
  });

export const useOrder = (id: string | undefined) =>
  useQuery({
    queryKey: ['orders', id],
    queryFn: () => get<Order>(`/api/v1/orders/${id}`),
    enabled: !!id,
  });

export function useOrderMutations() {
  const qc = useQueryClient();
  const invalidate = () => {
    qc.invalidateQueries({ queryKey: ['orders'] });
    qc.invalidateQueries({ queryKey: ['dashboard'] });
  };
  return {
    create: useMutation({
      mutationFn: (input: OrderCreateInput) => post<Order>('/api/v1/orders', input),
      onSuccess: invalidate,
    }),
    setStatus: useMutation({
      mutationFn: ({ id, status, note }: { id: string; status: OrderStatus; note?: string }) =>
        patch<Order>(`/api/v1/orders/${id}/status`, { status, note }),
      // optimistic board move — rollback on error
      onMutate: async ({ id, status }) => {
        await qc.cancelQueries({ queryKey: ['orders', 'board'] });
        const prev = qc.getQueryData<OrderBoard>(['orders', 'board']);
        if (prev) {
          const columns = Object.fromEntries(
            Object.entries(prev.columns).map(([col, orders]) => [col, orders.filter((o) => o.id !== id)]),
          ) as OrderBoard['columns'];
          const moved = Object.values(prev.columns)
            .flat()
            .find((o) => o.id === id);
          if (moved) columns[status] = [{ ...moved, status }, ...columns[status]];
          qc.setQueryData<OrderBoard>(['orders', 'board'], { ...prev, columns });
        }
        return { prev };
      },
      onError: (_e, _v, ctx) => {
        if (ctx?.prev) qc.setQueryData(['orders', 'board'], ctx.prev);
      },
      onSettled: invalidate,
    }),
    // these refuse when a colleague got there first: either way, show what is true now
    ship: useMutation({
      mutationFn: ({ id, courierName, trackingId }: { id: string; courierName: string; trackingId: string }) =>
        post<Order>(`/api/v1/orders/${id}/ship`, { courierName, trackingId }),
      onSettled: invalidate,
    }),
    resendCodConfirmation: useMutation({
      mutationFn: (id: string) => post<{ ok: boolean }>(`/api/v1/orders/${id}/resend-confirmation`),
      onSuccess: invalidate,
    }),
    // seller's verdict on a UPI transfer the buyer reported; `was` is the status it was given on
    confirmPayment: useMutation({
      mutationFn: ({ id, approved, was }: { id: string; approved: boolean; was: string }) =>
        post<{ ok: boolean }>(`/api/v1/orders/${id}/payment/confirm`, { approved, was }),
      onSettled: invalidate,
    }),
    changeAddress: useMutation({
      mutationFn: ({ id, address, was }: { id: string; address: Address; was: Address }) =>
        patch<Order>(`/api/v1/orders/${id}/address`, { address, was }),
      onSettled: invalidate,
    }),
    // each order moves through the same guarded transition; failures are listed, not fatal
    bulkStatus: useMutation({
      mutationFn: ({ ids, status }: { ids: string[]; status: OrderStatus }) =>
        post<{ updated: number; results: { id: string; ok: boolean; error?: string }[] }>('/api/v1/orders/bulk-status', { ids, status }),
      onSuccess: invalidate,
    }),
  };
}

/** Buyers who verified their number at checkout in the last week but did not order. */
export const useAbandonedCheckouts = () =>
  useQuery({
    queryKey: ['orders', 'abandoned'],
    queryFn: () => get<{ checkouts: AbandonedCheckout[] }>('/api/v1/orders/abandoned'),
    select: (d) => d.checkouts,
  });
