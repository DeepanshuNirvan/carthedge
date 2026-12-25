import { useEffect, useRef, useState } from 'react';
import { Link, useLocation } from 'react-router-dom';
import { motion } from 'framer-motion';
import { BadgeCheck, Banknote, CreditCard, MapPinOff, PackageX, ShieldCheck, Smartphone, Tag, Truck, Wallet } from 'lucide-react';
import type { Address, CheckoutInfo, MarketingConsent, OnlinePayment, OrderRef, PlacedOrder, Quote } from '@/api/types';
import {
  buyerPay,
  buyerVerifyPayment,
  fetchQuote,
  placeLinkOrder,
  placeStoreOrder,
  sendOtp,
  useServiceability,
  verifyOtp,
  type BuyerOrderInput,
} from '@/api/storefront';
import { ApiError } from '@/api/http';
import { useRazorpay } from '@/hooks/useRazorpay';
import { addressSchema, emailSchema, phoneSchema } from '@/lib/validators';
import { toast } from '@/store/ui';
import { cn } from '@/lib/cn';
import { MoneyText } from '@/ui/MoneyText';
import { SuccessMark } from '@/ui/SuccessMark';
import { Spinner } from '@/ui/Spinner';
import { buttonLink } from '@/ui/buttonLink';
import { Button } from '@/ui/Button';
import { Field, Input, Textarea } from '@/ui/Input';
import { EmptyState } from '@/ui/EmptyState';
import { Stepper } from '@/ui/Stepper';
import { UpiPayPanel } from './UpiPayPanel';

type Step = 'details' | 'otp' | 'payment' | 'done';

export type CheckoutContext = {
  businessCode: string;
  businessName: string;
  linkToken?: string;
  items?: OrderRef[];
  subtotal: number;
  shippingFee: number;
  codEnabled: boolean;
  /** 'gateway' = Razorpay checkout, 'upi' = direct transfer to the seller's VPA,
   *  'none' = the seller can only take COD. */
  onlinePayment: OnlinePayment;
};

const steps = ['Details', 'Verify', 'Pay'];
const stepIndex: Record<Step, number> = { details: 0, otp: 1, payment: 2, done: 3 };

const emptyAddress: Address = { line: '', city: '', state: '', pincode: '' };
const gstinShape = /^[0-9]{2}[A-Z]{5}[0-9]{4}[A-Z][1-9A-Z]Z[0-9A-Z]$/;

// What the buyer typed, for this tab: a stray tap outside, or a page the phone
// reloads while they read the code in WhatsApp, must not cost them the form.
const DRAFT = 'carthedge-checkout';
const readDraft = (): Partial<{ name: string; phone: string; email: string; address: Address; notes: string }> => {
  try {
    return JSON.parse(sessionStorage.getItem(DRAFT) ?? '{}');
  } catch {
    return {}; // storage is blocked: the form starts empty
  }
};

/** onDone: the order exists, paid or not. onBack: to the items, when the shop cannot fill them as asked. */
export function CheckoutFlow({ ctx, onDone, onBack }: { ctx: CheckoutContext; onDone: () => void; onBack: () => void }) {
  const { state } = useLocation();
  const [step, setStep] = useState<Step>('details');
  const [busy, setBusy] = useState(false);
  const [draft] = useState(readDraft);
  const [name, setName] = useState(draft.name ?? '');
  const [phone, setPhone] = useState(draft.phone ?? '');
  const [email, setEmail] = useState(draft.email ?? '');
  const [address, setAddress] = useState<Address>(draft.address ?? emptyAddress);
  const [notes, setNotes] = useState(draft.notes ?? '');
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [otp, setOtp] = useState('');
  const [resendIn, setResendIn] = useState(0);
  const [orderToken, setOrderToken] = useState('');
  const [placed, setPlaced] = useState<PlacedOrder | null>(null);
  const [paid, setPaid] = useState(false);
  const [problem, setProblem] = useState('');
  // set when the seller collects on UPI instead of a gateway
  const [upiInfo, setUpiInfo] = useState<CheckoutInfo | null>(null);
  const otpRef = useRef<HTMLInputElement>(null);
  // the server prices the cart (coupon, reseller price, free shipping, COD
  // charge, online discount); the page only shows what it says
  const [quote, setQuote] = useState<Quote | null>(null);
  const [coupon, setCoupon] = useState('');
  const [couponError, setCouponError] = useState('');
  const [applying, setApplying] = useState(false);
  const [gstOpen, setGstOpen] = useState(false);
  const [buyerGstin, setBuyerGstin] = useState('');
  const [buyerCompany, setBuyerCompany] = useState('');
  // WhatsApp offers: an unticked box with the store's own wording, shown once the number is verified
  const [marketing, setMarketing] = useState<MarketingConsent | null>(null);
  const [offers, setOffers] = useState(false);

  useEffect(() => {
    try {
      // ordered: the next one to use this phone may be someone else
      if (placed) sessionStorage.removeItem(DRAFT);
      else sessionStorage.setItem(DRAFT, JSON.stringify({ name, phone, email, address, notes }));
    } catch {
      // storage is blocked: nothing is kept
    }
  }, [placed, name, phone, email, address, notes]);

  const openRazorpay = useRazorpay();

  const { data: reach, isFetching: checkingPincode } = useServiceability(ctx.businessCode, address.pincode, ctx.codEnabled);
  const undeliverable = reach?.checked === true && !reach.serviceable;
  // COD is only offered where the courier actually collects it
  const codAvailable = ctx.codEnabled && (reach?.checked !== true || reach.codAvailable);
  const prepaidAvailable = ctx.onlinePayment !== 'none';
  const [method, setMethod] = useState<'prepaid' | 'cod'>(prepaidAvailable ? 'prepaid' : 'cod');
  const codAllowed = codAvailable && quote?.codAvailable !== false;
  const totals = quote ? quote[method] : null;
  const total = totals?.total ?? ctx.subtotal + ctx.shippingFee;

  const loadQuote = async (offerCode: string, token = orderToken) => {
    const q = await fetchQuote(ctx.businessCode, {
      items: ctx.items,
      linkToken: ctx.linkToken,
      offerCode: offerCode || undefined,
      phone,
      orderToken: token || undefined,
    });
    setQuote(q);
    return q;
  };

  // a cart the shop cannot fill is said at once, with the way back to the items
  const checkCart = (token?: string) =>
    loadQuote('', token).catch((e) => {
      if (e instanceof ApiError && e.status === 400) setProblem(e.message);
    });

  // before any typing, not after the address and the code
  useEffect(() => {
    checkCart();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const applyCoupon = async () => {
    const code = coupon.trim().toUpperCase();
    setApplying(true);
    setCouponError('');
    try {
      const q = await loadQuote(code);
      if (q.offerError) {
        setCouponError(q.offerError);
        await loadQuote('');
      } else if (code) {
        toast('success', `${code} applied`);
      }
    } catch (e) {
      setCouponError(e instanceof Error ? e.message : 'Could not check this code');
    } finally {
      setApplying(false);
    }
  };

  // never leave a method selected that this seller cannot actually accept
  useEffect(() => {
    if (!codAllowed && method === 'cod' && prepaidAvailable) setMethod('prepaid');
    if (!prepaidAvailable && method === 'prepaid') setMethod('cod');
  }, [codAllowed, prepaidAvailable, method]);

  useEffect(() => {
    if (resendIn <= 0) return;
    const t = setTimeout(() => setResendIn(resendIn - 1), 1000);
    return () => clearTimeout(t);
  }, [resendIn]);

  const validateDetails = () => {
    const next: Record<string, string> = {};
    if (name.trim().length < 2 || !/\p{L}/u.test(name)) next.name = 'Tell us who to deliver to';
    const phoneResult = phoneSchema.safeParse(phone);
    if (!phoneResult.success) next.phone = phoneResult.error.issues[0].message;
    if (email.trim() && !emailSchema.safeParse(email).success) next.email = 'Enter a valid email, or leave it empty';
    const addressResult = addressSchema.safeParse(address);
    if (!addressResult.success) {
      for (const issue of addressResult.error.issues) next[String(issue.path[0])] = issue.message;
    }
    setErrors(next);
    return Object.keys(next).length === 0 ? phoneResult.data : null;
  };

  const requestOtp = async () => {
    const cleanPhone = validateDetails();
    if (!cleanPhone) return;
    setBusy(true);
    try {
      await sendOtp(ctx.businessCode, cleanPhone, email || undefined);
      setPhone(cleanPhone);
      setOtp('');
      setStep('otp');
      setResendIn(30);
      setTimeout(() => otpRef.current?.focus(), 320);
    } catch (e) {
      toast('error', 'Could not send OTP', e instanceof Error ? e.message : undefined);
    } finally {
      setBusy(false);
    }
  };

  const confirmOtp = async () => {
    if (otp.length < 6) return;
    setBusy(true);
    try {
      const res = await verifyOtp(ctx.businessCode, phone, otp, { items: ctx.items, linkToken: ctx.linkToken });
      setOrderToken(res.orderToken);
      setMarketing(res.marketing ?? null);
      // a verified buyer gets their own price (reseller) and coupon limits
      checkCart(res.orderToken);
      // repeat buyers get their saved details back
      if (res.prefill) {
        if (res.prefill.name && !name) setName(res.prefill.name);
        if (res.prefill.email && !email) setEmail(res.prefill.email);
        if (res.prefill.address?.line && !address.line) setAddress(res.prefill.address);
      }
      setStep('payment');
    } catch (e) {
      toast('error', 'Wrong or expired code', e instanceof Error ? e.message : undefined);
    } finally {
      setBusy(false);
    }
  };

  // pays for an order that exists: all of it, or a COD order's token
  const pay = async (order: PlacedOrder) => {
    const info = await buyerPay(order.orderCode, order.next === 'pay' ? 'order' : 'token');
    if (info.mode === 'upi') {
      // no gateway on this seller: the buyer transfers to their UPI ID and reports it
      setUpiInfo(info);
      return;
    }
    const res = await openRazorpay(info, { name, contact: phone, email });
    await buyerVerifyPayment({
      razorpayOrderId: res.razorpay_order_id,
      razorpayPaymentId: res.razorpay_payment_id,
      signature: res.razorpay_signature,
    });
    setPaid(true);
  };

  const placeOrder = async () => {
    setBusy(true);
    let order: PlacedOrder | undefined;
    try {
      const input: BuyerOrderInput = {
        orderToken,
        name,
        phone,
        email: email || undefined,
        address,
        items: ctx.items,
        paymentMethod: method,
        notes: notes || undefined,
        offerCode: quote?.offerCode && !quote.offerError ? quote.offerCode : undefined,
        buyerGstin: gstOpen && buyerGstin.trim() ? buyerGstin.trim().toUpperCase() : undefined,
        buyerCompany: gstOpen && buyerCompany.trim() ? buyerCompany.trim() : undefined,
        marketingOptIn: offers || undefined,
      };
      order = ctx.linkToken
        ? await placeLinkOrder(ctx.businessCode, ctx.linkToken, input)
        : await placeStoreOrder(ctx.businessCode, input);
      setPlaced(order);
      if (order.next === 'pay') await pay(order);
    } catch (e) {
      const msg = e instanceof Error ? e.message : undefined;
      if (!order && e instanceof ApiError && e.status === 401) {
        // the code is good for 15 minutes: prove the number again, everything typed is kept
        toast('error', 'Verify your number again', 'Your code has expired. Tap Continue for a new one.');
        setStep('details');
      } else {
        toast('error', order ? 'Payment not completed' : 'Order not placed', msg);
        // refused: the last piece may have just sold, or the coupon run out
        if (!order && e instanceof ApiError && e.status === 400) checkCart();
      }
    } finally {
      setBusy(false);
    }
    // placed, paid or not: from here it is paid for or tracked, never placed a second time
    if (order) {
      setStep('done');
      onDone();
    }
  };

  const payPlaced = async () => {
    if (!placed) return;
    setBusy(true);
    try {
      await pay(placed);
    } catch (e) {
      const msg = e instanceof Error ? e.message : '';
      // paid a moment ago, but the window closed before it said so: the server found it
      if (msg.includes('already paid')) setPaid(true);
      else toast('error', 'Payment not completed', msg || undefined);
    } finally {
      setBusy(false);
    }
  };

  const slide = {
    initial: { opacity: 0, x: 28 },
    animate: { opacity: 1, x: 0 },
    exit: { opacity: 0, x: -28 },
    transition: { duration: 0.26, ease: [0.16, 1, 0.3, 1] as const },
  };

  if (problem) {
    return (
      <EmptyState
        icon={<PackageX className="size-5" />}
        title="Not available as chosen"
        message={`${problem.charAt(0).toUpperCase()}${problem.slice(1)}. Change your items to go on.`}
        action={<Button onClick={onBack}>Change items</Button>}
      />
    );
  }

  // the order is saved, but the buyer closed the payment window or it failed
  const unpaid = placed?.next === 'pay' && !paid && !upiInfo;

  return (
    <div className="flex flex-col gap-5">
      {step !== 'done' && <Stepper steps={steps} current={stepIndex[step]} />}

      {/* no exit wait: a buyer or seller who leaves for WhatsApp to read a code must come back to the next step, and a backgrounded page can stall an exit animation */}
      <>
        {step === 'details' && (
          <motion.div key="details" {...slide} className="flex flex-col gap-4">
            <Field label="Full name" error={errors.name}>
              <Input autoComplete="name" value={name} onChange={(e) => setName(e.target.value)} />
            </Field>
            <Field label="Mobile number" error={errors.phone} hint="We send a one-time code to confirm">
              <Input
                type="tel"
                inputMode="numeric"
                autoComplete="tel"
                placeholder="10-digit mobile number"
                value={phone}
                onChange={(e) => setPhone(e.target.value)}
              />
            </Field>
            <Field label="Email" optional error={errors.email}>
              <Input type="email" autoComplete="email" value={email} onChange={(e) => setEmail(e.target.value)} />
            </Field>
            <Field label="Delivery address" error={errors.line}>
              <Textarea
                rows={2}
                autoComplete="street-address"
                placeholder="House / flat, street, landmark"
                value={address.line}
                onChange={(e) => setAddress({ ...address, line: e.target.value })}
              />
            </Field>
            <div className="grid grid-cols-2 gap-3">
              <Field label="City" error={errors.city}>
                <Input autoComplete="address-level2" value={address.city} onChange={(e) => setAddress({ ...address, city: e.target.value })} />
              </Field>
              <Field label="State" error={errors.state}>
                <Input autoComplete="address-level1" value={address.state} onChange={(e) => setAddress({ ...address, state: e.target.value })} />
              </Field>
            </div>
            <Field label="Pincode" error={errors.pincode} hint="Wrong pincodes are the top cause of failed deliveries">
              <Input
                inputMode="numeric"
                autoComplete="postal-code"
                maxLength={6}
                value={address.pincode}
                onChange={(e) => setAddress({ ...address, pincode: e.target.value.replace(/\D/g, '') })}
                aria-describedby="pincodeReach"
              />
            </Field>
            <p id="pincodeReach" aria-live="polite" className="-mt-2 flex items-start gap-1.5 text-xs">
              {checkingPincode ? (
                <span className="flex items-center gap-1.5 text-low">
                  <Spinner className="size-3.5" /> Checking delivery to this pincode
                </span>
              ) : undeliverable ? (
                <span className="flex items-start gap-1.5 text-danger-ink">
                  <MapPinOff className="mt-px size-3.5 shrink-0" aria-hidden />
                  Couriers do not deliver to {address.pincode}. Check the pincode, or message the seller for options.
                </span>
              ) : reach?.checked ? (
                <span className="flex items-start gap-1.5 text-jade-ink">
                  <Truck className="mt-px size-3.5 shrink-0" aria-hidden />
                  Delivers to {address.pincode}
                  {reach.estimatedDays > 0 && ` in about ${reach.estimatedDays} days`}
                  {ctx.codEnabled && !reach.codAvailable && ' · cash on delivery not available here'}
                </span>
              ) : null}
            </p>
            <Field label="Note for the seller" optional>
              <Input placeholder="Gift wrap, delivery time…" value={notes} onChange={(e) => setNotes(e.target.value)} />
            </Field>
            <Button size="lg" loading={busy} disabled={undeliverable} onClick={requestOtp}>
              Continue
            </Button>
            {/* notice at collection (DPDP Act): what the details are for */}
            <p className="text-center text-xs leading-relaxed text-low">
              {ctx.businessName} uses these details to deliver this order and message you about it, including one reminder if you
              verify your number but don’t finish.{' '}
              <Link to="/privacy" target="_blank" className="underline underline-offset-2 hover:text-mid">
                How your data is handled
              </Link>
            </p>
          </motion.div>
        )}

        {step === 'otp' && (
          <motion.div key="otp" {...slide} className="flex flex-col gap-4">
            <div className="flex flex-col items-center gap-2 py-2 text-center">
              <span className="flex size-12 items-center justify-center rounded-full bg-jade-500/12 text-jade-ink">
                <Smartphone className="size-6" />
              </span>
              <p className="text-sm text-mid">
                Code sent to <span className="font-mono font-medium text-hi">+91 {phone}</span>
              </p>
              <button onClick={() => setStep('details')} className="text-xs text-jade-ink hover:underline">
                Change number
              </button>
            </div>
            <Field label="Enter the 6-digit code">
              <Input
                ref={otpRef}
                inputMode="numeric"
                autoComplete="one-time-code"
                maxLength={6}
                value={otp}
                onChange={(e) => setOtp(e.target.value.replace(/\D/g, ''))}
                className="h-14 text-center text-2xl font-semibold tracking-[0.55em] tnum"
              />
            </Field>
            <Button size="lg" loading={busy} disabled={otp.length < 6} onClick={confirmOtp}>
              Verify
            </Button>
            <button
              disabled={resendIn > 0 || busy}
              onClick={requestOtp}
              className="text-center text-xs text-mid transition-colors hover:text-hi disabled:opacity-50"
            >
              {resendIn > 0 ? `Resend code in ${resendIn}s` : 'Resend code'}
            </button>
          </motion.div>
        )}

        {step === 'payment' && (
          <motion.div key="payment" {...slide} className="flex flex-col gap-4">
            <div className="rounded-lg bg-[rgb(var(--field)/0.05)] p-4 hairline">
              <dl className="flex flex-col gap-1.5 text-sm">
                <div className="flex justify-between text-mid">
                  <dt>Items</dt>
                  <dd><MoneyText paise={totals?.subtotal ?? ctx.subtotal} /></dd>
                </div>
                {!!totals?.discount && (
                  <div className="flex justify-between text-jade-ink">
                    <dt>Coupon {quote?.offerCode}</dt>
                    <dd>-<MoneyText paise={totals.discount} /></dd>
                  </div>
                )}
                {!!totals?.prepaidDiscount && (
                  <div className="flex justify-between text-jade-ink">
                    <dt>Online payment discount</dt>
                    <dd>-<MoneyText paise={totals.prepaidDiscount} /></dd>
                  </div>
                )}
                <div className="flex justify-between text-mid">
                  <dt>Shipping</dt>
                  <dd>{(totals?.shipping ?? ctx.shippingFee) > 0 ? <MoneyText paise={totals?.shipping ?? ctx.shippingFee} /> : 'Free'}</dd>
                </div>
                {!!totals?.codFee && (
                  <div className="flex justify-between text-mid">
                    <dt>Cash on delivery charge</dt>
                    <dd><MoneyText paise={totals.codFee} /></dd>
                  </div>
                )}
                <div className="flex justify-between border-t pt-2 font-semibold text-hi">
                  <dt>Total</dt>
                  <dd><MoneyText paise={total} /></dd>
                </div>
              </dl>
            </div>

            <form
              className="flex flex-col gap-1.5"
              onSubmit={(e) => {
                e.preventDefault();
                applyCoupon();
              }}
            >
              <div className="flex gap-2">
                <div className="relative flex-1">
                  <Tag className="pointer-events-none absolute left-3.5 top-1/2 size-4 -translate-y-1/2 text-low" aria-hidden />
                  <Input
                    aria-label="Coupon code"
                    placeholder="Coupon code"
                    autoCapitalize="characters"
                    value={coupon}
                    onChange={(e) => {
                      setCoupon(e.target.value);
                      setCouponError('');
                    }}
                    className="pl-10 uppercase"
                  />
                </div>
                <Button type="submit" variant="secondary" loading={applying} disabled={!coupon.trim() && !quote?.offerCode}>
                  {quote?.offerCode && coupon.trim().toUpperCase() === quote.offerCode ? 'Applied' : 'Apply'}
                </Button>
              </div>
              {couponError && (
                <p role="alert" className="text-xs font-medium text-danger-ink">
                  {couponError}
                </p>
              )}
            </form>

            <fieldset>
              <legend className="mb-2 text-sm font-medium text-hi">Payment method</legend>
              <div className="flex flex-col gap-2">
                {prepaidAvailable && (
                  <button
                    onClick={() => setMethod('prepaid')}
                    className={cn(
                      'flex min-h-16 items-center gap-3 rounded-lg p-4 text-left transition duration-micro ease-spring active:scale-[0.99]',
                      method === 'prepaid' ? 'bg-jade-500/10 shadow-[inset_0_0_0_1.5px_rgb(var(--jade-500))]' : 'neu',
                    )}
                  >
                    <CreditCard className={cn('size-5', method === 'prepaid' ? 'text-jade-ink' : 'text-mid')} />
                    <span className="flex-1">
                      <span className="block text-sm font-medium text-hi">
                        {ctx.onlinePayment === 'upi' ? 'Pay now by UPI' : 'Pay now by UPI or card'}
                      </span>
                      <span className="block text-xs text-low">
                        {quote?.prepaid.prepaidDiscount ? (
                          <span className="font-medium text-jade-ink">
                            Save <MoneyText paise={quote.prepaid.prepaidDiscount} className="text-xs" />.{' '}
                          </span>
                        ) : null}
                        {ctx.onlinePayment === 'upi'
                          ? `GPay, PhonePe or Paytm, straight to ${ctx.businessName}`
                          : 'Fastest dispatch, secured by Razorpay'}
                      </span>
                    </span>
                    {method === 'prepaid' && <BadgeCheck className="size-5 text-jade-ink" />}
                  </button>
                )}

                {codAvailable && !codAllowed && quote?.codLimit ? (
                  <p className="rounded-lg p-4 text-xs text-low neu">
                    Cash on delivery is available on orders up to <MoneyText paise={quote.codLimit} className="text-xs" />.
                  </p>
                ) : null}
                {codAllowed && (
                  <button
                    onClick={() => setMethod('cod')}
                    className={cn(
                      'flex min-h-16 items-center gap-3 rounded-lg p-4 text-left transition duration-micro ease-spring active:scale-[0.99]',
                      method === 'cod' ? 'bg-gold-400/10 shadow-[inset_0_0_0_1.5px_rgb(var(--gold-400))]' : 'neu',
                    )}
                  >
                    <Banknote className={cn('size-5', method === 'cod' ? 'text-gold-ink' : 'text-mid')} />
                    <span className="flex-1">
                      <span className="block text-sm font-medium text-hi">Cash on delivery</span>
                      <span className="block text-xs text-low">
                        {quote?.cod.codFee ? (
                          <>
                            <MoneyText paise={quote.cod.codFee} className="text-xs" /> extra.{' '}
                          </>
                        ) : null}
                        Confirm the order after placing it
                      </span>
                    </span>
                    {method === 'cod' && <BadgeCheck className="size-5 text-gold-ink" />}
                  </button>
                )}
              </div>
            </fieldset>

            <div className="flex flex-col gap-3">
              <button
                type="button"
                onClick={() => setGstOpen((v) => !v)}
                className="self-start text-xs font-medium text-jade-ink hover:underline"
                aria-expanded={gstOpen}
              >
                {gstOpen ? 'Remove GST details' : 'Buying for a business? Add GST details'}
              </button>
              {gstOpen && (
                <div className="grid gap-3 sm:grid-cols-2">
                  <Field
                    label="GSTIN"
                    error={buyerGstin && !gstinShape.test(buyerGstin.trim().toUpperCase()) ? 'Check the 15-character GSTIN' : undefined}
                  >
                    <Input value={buyerGstin} maxLength={15} autoCapitalize="characters" onChange={(e) => setBuyerGstin(e.target.value)} className="uppercase" />
                  </Field>
                  <Field label="Business name">
                    <Input value={buyerCompany} maxLength={200} onChange={(e) => setBuyerCompany(e.target.value)} />
                  </Field>
                </div>
              )}
            </div>

            {/* optional and separate from the order: WhatsApp and the DPDP Act need a clear, unticked yes */}
            {marketing &&
              (marketing.optedIn ? (
                <p className="text-xs leading-relaxed text-low">
                  You get offers from {ctx.businessName} on WhatsApp. You can stop them any time from your order page.
                </p>
              ) : (
                <label className="flex cursor-pointer items-start gap-3 rounded-lg p-3.5 neu">
                  <input
                    type="checkbox"
                    className="mt-0.5 size-4 shrink-0 accent-jade-500"
                    checked={offers}
                    onChange={(e) => setOffers(e.target.checked)}
                  />
                  <span className="text-sm leading-snug text-mid">
                    {marketing.wording} <span className="text-low">Optional.</span>
                  </span>
                </label>
              ))}

            <Button
              size="lg"
              loading={busy}
              disabled={gstOpen && !!buyerGstin && !gstinShape.test(buyerGstin.trim().toUpperCase())}
              onClick={placeOrder}
            >
              {method === 'cod' ? 'Place COD order' : <>Pay <MoneyText paise={total} className="font-semibold" /></>}
            </Button>
            <p className="flex flex-wrap items-center justify-center gap-1.5 text-xs text-low">
              <ShieldCheck className="size-3.5" /> Your payment goes directly to {ctx.businessName}.
              <Link to={`/s/${ctx.businessCode}/policies`} target="_blank" className="underline underline-offset-2 hover:text-mid">
                Returns and policies
              </Link>
            </p>
            {!prepaidAvailable && (
              <p className="text-center text-xs text-low">
                {ctx.businessName} accepts cash on delivery only right now.
              </p>
            )}
          </motion.div>
        )}

        {step === 'done' && placed && (
          <motion.div
            key="done"
            initial={{ opacity: 0, scale: 0.94 }}
            animate={{ opacity: 1, scale: 1 }}
            transition={{ duration: 0.4, ease: [0.16, 1, 0.3, 1] }}
            className="flex flex-col items-center gap-4 py-6 text-center"
          >
            {unpaid ? (
              <span className="flex size-18 items-center justify-center rounded-full bg-gold-400/14">
                <Wallet className="size-8 text-gold-ink" aria-hidden />
              </span>
            ) : (
              <SuccessMark />
            )}
            <div>
              <h3 className="text-d4 font-semibold text-hi">{unpaid ? 'Payment not finished' : 'Order placed'}</h3>
              <p className="mt-1 text-sm text-mid">
                Order <span className="font-mono font-medium text-hi">{placed.orderCode}</span>,{' '}
                <MoneyText paise={placed.total} className="font-semibold text-hi" />
                {placed.next === 'pay' && paid && ' paid'}
              </p>
            </div>

            {unpaid && (
              <div className="w-full">
                <Button size="lg" className="w-full" loading={busy} onClick={payPlaced}>
                  Pay <MoneyText paise={placed.total} className="font-semibold" />
                </Button>
                <p className="mt-3 text-xs leading-relaxed text-low">
                  Your items are held for 48 hours. You can also pay later from the order page.
                </p>
              </div>
            )}

            {upiInfo && (
              <div className="w-full">
                <UpiPayPanel info={upiInfo} />
              </div>
            )}

            {placed.next === 'codPending' && paid && (
              <p className="w-full rounded-lg bg-jade-500/10 p-4 text-sm text-jade-ink">
                <MoneyText paise={placed.tokenAmount} /> token paid. Your order is confirmed for delivery.
              </p>
            )}
            {placed.next === 'codPending' && !paid && (
              <div className="w-full rounded-lg bg-gold-400/10 p-4 text-left shadow-[inset_0_0_0_1px_rgb(var(--gold-400)/0.25)]">
                <p className="text-sm font-medium text-gold-ink">One last step</p>
                <p className="mt-1 text-xs leading-relaxed text-mid">
                  {ctx.businessName} will message you on WhatsApp to confirm this COD order before dispatch.
                  {placed.tokenAmount > 0 && (
                    <>
                      {' '}
                      Paying a small token of <MoneyText paise={placed.tokenAmount} className="text-xs" /> now confirms it
                      instantly and it is adjusted in your bill.
                    </>
                  )}
                </p>
                {placed.tokenAmount > 0 && !upiInfo && (
                  <Button variant="gold" size="sm" className="mt-3" loading={busy} onClick={payPlaced}>
                    Pay <MoneyText paise={placed.tokenAmount} className="font-semibold" /> token
                  </Button>
                )}
              </div>
            )}

            {/* it takes the open cart's place in the history: Back lands on the shop, not on an empty cart */}
            <Link to={`/o/${placed.orderCode}`} state={{ phone }} replace={state?.cart === true} className={buttonLink('secondary')}>
              Track this order
            </Link>
          </motion.div>
        )}
      </>
    </div>
  );
}
