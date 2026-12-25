import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { del, get, post } from './http';
import type { Capability, CheckoutInfo, PlanQuote, PriceList, Subscription } from './types';

type SubscriptionResponse = {
  subscription: Subscription;
  /** orders above the quota this period and their fee before GST, capped at overageCap (0 = no cap) */
  overageFee: number;
  overageOrders: number;
  overageCap: number;
  overageCapped: boolean;
  /** what renewing the current plan costs now, GST included; absent when the plan is no longer sold */
  renewal?: PlanQuote;
};

const priceList = () => get<PriceList>('/api/v1/plans', undefined, 'none');

/** The plans on sale, prices before GST. */
export const usePlans = () =>
  useQuery({ queryKey: ['plans'], queryFn: priceList, select: (d) => d.plans, staleTime: 5 * 60_000 });

/** The whole price list: plans, the GST rate checkout adds, the WhatsApp add-on and top-ups. */
export const usePriceList = () => useQuery({ queryKey: ['plans'], queryFn: priceList, staleTime: 5 * 60_000 });

/**
 * The plan, its usage and the renewal price. Usage moves while the seller
 * works, so it is refetched every minute on top of the live events.
 */
export const useSubscriptionInfo = () =>
  useQuery({
    queryKey: ['subscription'],
    queryFn: () => get<SubscriptionResponse>('/api/v1/subscription'),
    refetchInterval: 60_000,
  });

/** What a plan (and the WhatsApp add-on) would cost this seller now, priced by the server. */
export const useQuote = (planCode: string | undefined, whatsapp: boolean) =>
  useQuery({
    queryKey: ['subscription', 'quote', planCode, whatsapp],
    queryFn: () => get<PlanQuote>(`/api/v1/subscription/quote?plan=${encodeURIComponent(planCode!)}${whatsapp ? '&whatsapp=1' : ''}`),
    enabled: !!planCode,
    // the old total stays on screen while the new one loads, instead of a blank
    placeholderData: keepPreviousData,
  });

export const useSubscription = () => {
  const { data, ...rest } = useSubscriptionInfo();
  return { ...rest, data: data?.subscription };
};

/**
 * Plan entitlements, straight from the subscription the API enforces — the UI
 * never keeps its own copy of who gets what.
 */
export const useCan = (capability: Capability) => {
  const { data: sub } = useSubscription();
  // a plan that did not load is unknown, not missing the feature
  return { allowed: !!sub?.capabilities?.includes(capability), planName: sub?.planName ?? '', isLoading: !sub };
};

export const subscriptionCheckout = (planCode: string, whatsapp = false) =>
  post<CheckoutInfo & { quote: PlanQuote }>('/api/v1/subscription/checkout', { planCode, whatsapp });

/** A one-time pack; settled by the same verify as a plan. */
export const topupCheckout = (pack: 'ai' | 'wa') => post<CheckoutInfo & { quote: PlanQuote }>('/api/v1/subscription/topup', { pack });

export const subscriptionVerify = (payload: {
  razorpayOrderId: string;
  razorpayPaymentId: string;
  signature: string;
}) => post<{ ok: boolean }>('/api/v1/subscription/verify', payload);

export function useCancelSubscription() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => post<{ ok: boolean }>('/api/v1/subscription/cancel'),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['subscription'] }),
  });
}

/** Autopay: a Razorpay subscription (card or UPI AutoPay mandate) renews the plan. */
export type AutopayStart = CheckoutInfo & { subscriptionId: string; planCode: string; firstChargeAt?: string };

export const startAutopay = (planCode: string) => post<AutopayStart>('/api/v1/subscription/autopay', { planCode });

export const verifyAutopay = (payload: { razorpayPaymentId: string; razorpaySubscriptionId: string; signature: string }) =>
  post<{ ok: boolean }>('/api/v1/subscription/autopay/verify', payload);

export function useCancelAutopay() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => del<{ ok: boolean }>('/api/v1/subscription/autopay'),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['subscription'] }),
  });
}

export const requestCustomPlan = (message: string, expectedOrders: number) =>
  post<{ ok: boolean }>('/api/v1/plans/custom-request', { message, expectedOrders });
