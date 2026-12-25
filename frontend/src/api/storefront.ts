import { useQuery } from '@tanstack/react-query';
import { get, post, request } from './http';
import { usePaged } from './paged';
import { lightPhoto } from './uploads';
import type {
  Address,
  CheckoutInfo,
  CodSummary,
  OrderRef,
  OtpVerifyResult,
  PlacedOrder,
  PublicProduct,
  Quote,
  ResolvedLink,
  ReturnInput,
  StoreHome,
  StorePolicyPage,
  TrackedOrder,
} from './types';

// All buyer endpoints are tokenless — auth: 'none' keeps seller/admin headers out.

export const useStore = (code: string, enabled = true) =>
  useQuery({
    queryKey: ['store', code],
    queryFn: () => get<StoreHome>(`/p/${code}/store`, undefined, 'none'),
    staleTime: 60_000,
    enabled: enabled && !!code,
  });

const SHELF = 24; // full rows at 2, 3 and 4 columns

/** The shelf, a page at a time. The server searches, sorts and filters: the page only ever holds part of a catalog. */
export const useStoreProducts = (
  code: string,
  /** maxPrice in rupees */
  filters: { search?: string; category?: string; sort?: string; inStock?: boolean; maxPrice?: number },
) =>
  usePaged(
    ['store', code, 'products', filters],
    (page) =>
      get<{ products: PublicProduct[] }>(`/p/${code}/store/products`, { ...filters, page, limit: SHELF }, 'none').then((d) => d.products),
    !!code,
    undefined,
    SHELF,
  );

export const useStoreProduct = (code: string, id: string | undefined) =>
  useQuery({
    queryKey: ['store', code, 'products', id],
    queryFn: () => get<{ product: PublicProduct }>(`/p/${code}/store/products/${id}`, undefined, 'none'),
    select: (d) => d.product,
    enabled: !!id,
  });

export type Serviceability = {
  serviceable: boolean;
  codAvailable: boolean;
  estimatedDays: number;
  /** false when no courier aggregator is configured — never block the sale on it */
  checked: boolean;
};

/** Courier reach for a pincode, checked before the order exists — undeliverable
 *  addresses are the top RTO cause. */
export const useServiceability = (code: string, pincode: string, cod: boolean) =>
  useQuery({
    queryKey: ['serviceability', code, pincode, cod],
    queryFn: () => get<Serviceability>(`/p/${code}/serviceability`, { pincode, cod }, 'none'),
    enabled: /^[1-9][0-9]{5}$/.test(pincode),
    staleTime: 10 * 60_000,
    retry: false,
  });

export const useResolvedLink = (code: string, token: string) =>
  useQuery({
    queryKey: ['link', code, token],
    // coming back to the tab refreshes the prices; only the first load is a click
    queryFn: ({ client, queryKey }) =>
      get<ResolvedLink>(`/p/${code}/${token}`, { again: client.getQueryData(queryKey) ? 1 : undefined }, 'none'),
  });

export const sendOtp = (code: string, phone: string, email?: string) =>
  post<{ ok: boolean }>(`/p/${code}/otp`, { phone, email }, 'none');

/** cart (items or the link token) lets a buyer who stops here get one reminder */
export const verifyOtp = (code: string, phone: string, otp: string, cart?: { items?: OrderRef[]; linkToken?: string }) =>
  post<OtpVerifyResult>(`/p/${code}/otp/verify`, { phone, code: otp, ...cart }, 'none');

/** Server-side pricing for both payment methods: coupon, charges, free shipping. */
export const fetchQuote = (
  code: string,
  input: { items?: OrderRef[]; linkToken?: string; offerCode?: string; phone?: string; orderToken?: string },
) => post<Quote>(`/p/${code}/quote`, input, 'none');

/** Today's prices for a cart that may have been filled days ago; a 400 names an item no longer on sale. */
export const useCartPrices = (code: string, items: OrderRef[], enabled: boolean) =>
  useQuery({
    queryKey: ['cartPrices', code, items.map((i) => [i.productId, i.variantId])],
    queryFn: () => fetchQuote(code, { items: items.map((i) => ({ ...i, qty: 1 })) }),
    enabled: enabled && items.length > 0,
  });

export const useStorePolicies = (code: string) =>
  useQuery({
    queryKey: ['store', code, 'policies'],
    queryFn: () => get<StorePolicyPage>(`/p/${code}/policies`, undefined, 'none'),
    staleTime: 60_000,
  });

export type BuyerOrderInput = {
  orderToken: string;
  name: string;
  phone: string;
  email?: string;
  address: Address;
  items?: OrderRef[];
  paymentMethod: 'cod' | 'prepaid';
  offerCode?: string;
  notes?: string;
  buyerGstin?: string;
  buyerCompany?: string;
  /** the unticked "offers on WhatsApp" box; true only when the buyer ticked it */
  marketingOptIn?: boolean;
};

export const placeStoreOrder = (code: string, input: BuyerOrderInput) =>
  post<PlacedOrder>(`/p/${code}/store/order`, input, 'none');

export const placeLinkOrder = (code: string, token: string, input: BuyerOrderInput) =>
  post<PlacedOrder>(`/p/${code}/${token}/order`, input, 'none');

export const joinWaitlist = (code: string, productId: string, phone: string) =>
  post<{ ok: boolean }>(`/p/${code}/waitlist`, { productId, phone }, 'none');

export const trackOrder = (orderCode: string, phone: string) =>
  get<TrackedOrder>(`/p/orders/${orderCode}/track`, { phone }, 'none');

export const buyerPay = (orderCode: string, kind: 'order' | 'token') =>
  post<CheckoutInfo>(`/p/orders/${orderCode}/pay`, { kind }, 'none');

/** Buyer reports the UTR of a UPI transfer they made straight to the seller's
 *  VPA. The seller verifies it against their bank alert. */
export const claimUpiPayment = (orderCode: string, reference: string) =>
  post<{ ok: boolean }>(`/p/orders/${orderCode}/upi-claim`, { reference }, 'none');

export const buyerVerifyPayment = (payload: {
  razorpayOrderId: string;
  razorpayPaymentId: string;
  signature: string;
}) => post<{ ok: boolean }>('/p/payments/verify', payload, 'none');

// token arrives in the buyer's WhatsApp confirmation link
export const useCodSummary = (orderCode: string, token: string) =>
  useQuery({
    queryKey: ['codSummary', orderCode, token],
    queryFn: () => get<CodSummary>(`/p/orders/${orderCode}/confirm`, { token }, 'none'),
    enabled: !!token,
  });

export const confirmCod = (orderCode: string, token: string) =>
  post<{ ok: boolean }>(`/p/orders/${orderCode}/confirm`, { token }, 'none');

// buyer self-service on the tracking page; each call carries a fresh OTP token
type BuyerAuth = { phone: string; orderToken: string };

export const buyerCancel = (orderCode: string, auth: BuyerAuth, reason: string) =>
  post<{ ok: boolean }>(`/p/orders/${orderCode}/cancel`, { ...auth, reason }, 'none');

export const buyerChangeAddress = (orderCode: string, auth: BuyerAuth, address: Address) =>
  post<{ ok: boolean }>(`/p/orders/${orderCode}/address`, { ...auth, address }, 'none');

export const buyerRequestReturn = (orderCode: string, auth: BuyerAuth, input: ReturnInput) =>
  post<{ code: string; status: string }>(`/p/orders/${orderCode}/returns`, { ...auth, ...input }, 'none');

export const buyerWithdrawReturn = (orderCode: string, returnId: string, auth: BuyerAuth) =>
  post<{ ok: boolean }>(`/p/orders/${orderCode}/returns/${returnId}/withdraw`, auth, 'none');

export const buyerSetMarketing = (orderCode: string, auth: BuyerAuth, optIn: boolean) =>
  post<{ ok: boolean; optedIn: boolean }>(`/p/orders/${orderCode}/marketing`, { ...auth, optIn }, 'none');

// the stop link at the foot of every broadcast: a signed token, no code needed
export type MarketingLink = { store: string; optedIn: boolean };
export const useMarketingLink = (token: string) =>
  useQuery({
    queryKey: ['marketingLink', token],
    queryFn: () => get<MarketingLink>(`/api/v1/marketing/${token}`, undefined, 'none'),
    enabled: !!token,
    retry: false,
  });
export const setMarketingLink = (token: string, optIn: boolean) =>
  post<MarketingLink>(`/api/v1/marketing/${token}`, { optIn }, 'none');

export async function buyerUploadPhoto(orderCode: string, auth: BuyerAuth, file: File) {
  const formData = new FormData();
  formData.append('phone', auth.phone);
  formData.append('orderToken', auth.orderToken);
  formData.append('file', await lightPhoto(file));
  const { url } = await request<{ url: string }>(`/p/orders/${orderCode}/uploads`, { method: 'POST', formData, auth: 'none' });
  return url;
}
