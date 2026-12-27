import { useEffect, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { createPortal } from 'react-dom';
import { ArrowUpRight, Check, FileText, MessageCircle, MessageSquarePlus, Printer, RefreshCw, Wallet } from 'lucide-react';
import {
  requestCustomPlan,
  startAutopay,
  subscriptionCheckout,
  subscriptionVerify,
  topupCheckout,
  useCancelAutopay,
  useCancelSubscription,
  usePriceList,
  useQuote,
  useSubscriptionInfo,
  verifyAutopay,
} from '@/api/plans';
import { usePlatformInvoices } from '@/api/invoices';
import type { Pack, Plan, PlatformInvoice, Subscription } from '@/api/types';
import { Switch } from '@/ui/Switch';
import { UsageMeters } from './UsageMeters';
import { GstDocument } from '../invoices/GstDocument';
import { useQueryClient } from '@tanstack/react-query';
import { useRazorpay } from '@/hooks/useRazorpay';
import { useBusiness } from '@/api/business';
import { toast } from '@/store/ui';
import { formatPaise } from '@/lib/money';
import { packValidity } from '@/lib/packs';
import { formatDate, daysLeft } from '@/lib/date';
import { PageHeader } from '../shell/PageHeader';
import { Card } from '@/ui/Card';
import { Button } from '@/ui/Button';
import { Badge, StatusChip } from '@/ui/Badge';
import { Field, Input, Textarea } from '@/ui/Input';
import { Modal } from '@/ui/Modal';
import { MoneyText } from '@/ui/MoneyText';
import { SkeletonRows } from '@/ui/Skeleton';
import { Table, Td, Th, Tr } from '@/ui/Table';
import { cn } from '@/lib/cn';

/** Autopay: a Razorpay mandate renews the plan, card or UPI AutoPay. */
function AutopayRow({ planCode, planName, endsAt, state }: { planCode: string; planName: string; endsAt: string; state: string }) {
  const openRazorpay = useRazorpay();
  const { data: business } = useBusiness();
  const cancel = useCancelAutopay();
  const qc = useQueryClient();
  const [busy, setBusy] = useState(false);
  const setUp = async () => {
    setBusy(true);
    try {
      const info = await startAutopay(planCode);
      const res = await openRazorpay(info, business && { name: business.ownerName, contact: business.phone, email: business.email });
      await verifyAutopay({
        razorpayPaymentId: res.razorpay_payment_id,
        razorpaySubscriptionId: res.razorpay_subscription_id ?? info.subscriptionId,
        signature: res.razorpay_signature,
      });
      qc.invalidateQueries({ queryKey: ['subscription'] });
      toast('success', 'Autopay is on', info.firstChargeAt ? `First charge on ${formatDate(info.firstChargeAt)}.` : 'Your plan renews by itself now.');
    } catch (e) {
      toast('error', 'Autopay not set up', e instanceof Error ? e.message : undefined);
    } finally {
      setBusy(false);
    }
  };
  const line =
    state === 'active'
      ? `Autopay is on: ${planName} renews by itself around ${formatDate(endsAt)}.`
      : state === 'pending'
        ? 'Autopay is waiting for you to approve the mandate in Razorpay.'
        : state === 'halted'
          ? 'Autopay stopped after renewal charges failed. Set it up again or renew by hand below.'
          : `Renew ${planName} automatically with your card or UPI AutoPay. Nothing is charged before ${formatDate(endsAt)}.`;
  return (
    <div className="flex flex-wrap items-center gap-3 border-t px-5 py-4 sm:px-6">
      <RefreshCw className={cn('size-4 shrink-0', state === 'active' ? 'text-jade-ink' : 'text-low')} aria-hidden />
      <p className="min-w-0 flex-1 basis-60 text-ui text-mid">{line}</p>
      {state === 'active' ? (
        <Button
          size="sm"
          variant="ghost"
          loading={cancel.isPending}
          onClick={() =>
            cancel.mutate(undefined, {
              onSuccess: () => toast('info', 'Autopay off', 'You keep access until the current period ends.'),
              onError: (e) => toast('error', 'Could not turn off autopay', e.message),
            })
          }
        >
          Turn off autopay
        </Button>
      ) : (
        <Button size="sm" variant="secondary" loading={busy} onClick={setUp}>
          {state === 'pending' || state === 'halted' ? 'Set up again' : 'Turn on autopay'}
        </Button>
      )}
    </div>
  );
}

/** CartHedge's GST invoices for what the seller paid. */
function BillingHistory() {
  const { data: invoices } = usePlatformInvoices();
  const { data: business } = useBusiness();
  const [open, setOpen] = useState<PlatformInvoice | null>(null);
  if (!invoices || invoices.length === 0) return null;
  const doc = open && <GstDocument doc={open.doc} number={open.number} date={open.createdAt} />;
  return (
    <>
      <h2 className="mb-3 mt-8 text-title font-semibold text-hi">Payments and invoices</h2>
      <Table>
        <thead>
          <tr>
            <Th>Invoice</Th>
            <Th className="hidden sm:table-cell">Plan</Th>
            <Th>Date</Th>
            <Th className="text-right">Amount</Th>
          </tr>
        </thead>
        <tbody>
          {invoices.map((inv) => (
            <Tr key={inv.id} onClick={() => setOpen(inv)} className="cursor-pointer">
              <Td className="font-mono text-xs font-medium text-jade-ink">
                <span className="inline-flex items-center gap-1.5">
                  <FileText className="size-3.5" aria-hidden /> {inv.number}
                </span>
              </Td>
              <Td className="hidden text-mid sm:table-cell">
                {inv.doc.lines[0]?.description}
                {inv.doc.lines.length > 1 && <span className="text-low"> +{inv.doc.lines.length - 1} more</span>}
              </Td>
              <Td className="text-xs text-low">{formatDate(inv.createdAt)}</Td>
              <Td className="text-right">
                <MoneyText paise={inv.total} />
              </Td>
            </Tr>
          ))}
        </tbody>
      </Table>
      {!business?.gstin && (
        <p className="mt-2 text-xs text-low">Add your GSTIN under Settings → GST so future invoices carry it for input credit.</p>
      )}
      <Modal open={!!open} onClose={() => setOpen(null)} title={`Invoice ${open?.number ?? ''}`} wide>
        {doc}
        <div className="mt-4 flex gap-2">
          <Button icon={<Printer className="size-4" />} onClick={() => window.print()}>
            Print or save PDF
          </Button>
          <Button variant="ghost" onClick={() => setOpen(null)}>
            Close
          </Button>
        </div>
      </Modal>
      {doc && createPortal(<div data-print className="hidden print:block">{doc}</div>, document.body)}
    </>
  );
}

/** "+ GST" beside a price, only while CartHedge charges GST at all. */
export const gstNote = (rate: number) => (rate > 0 ? ' + GST' : '');

/**
 * Paying for a plan: the server's quote, line by line with GST, and the
 * WhatsApp add-on as a choice where the plan does not include it.
 */
function PayModal({ plan, sub, addonPrice, addonChats, onClose, onPay, busy }: {
  plan: Plan;
  sub: Subscription;
  addonPrice: number;
  addonChats: number;
  onClose: () => void;
  onPay: (whatsapp: boolean) => void;
  busy: boolean;
}) {
  const [whatsapp, setWhatsapp] = useState(sub.whatsappAddon);
  const { data: q, error, isPlaceholderData } = useQuote(plan.code, whatsapp);
  const current = sub.planCode === plan.code;
  const paidDays = sub.status === 'active' || sub.status === 'cancelled' ? daysLeft(sub.endsAt) : 0;
  return (
    <Modal open onClose={onClose} title={`${current && sub.status !== 'trial' ? 'Renew' : 'Buy'} ${plan.name}`}>
      {q && !q.whatsappIncluded && (
        <div className="mb-4 flex items-center gap-3 rounded-xl p-3.5 hairline">
          <MessageCircle className="size-4 shrink-0 text-jade-ink" aria-hidden />
          <span className="min-w-0 flex-1 text-ui text-mid">
            <span className="block font-medium text-hi">
              Your own WhatsApp number{' '}
              <span className="font-normal text-mid">
                +<MoneyText paise={addonPrice} />
                {gstNote(q.gstRate)} a month
              </span>
            </span>
            The assistant answers there too, with {addonChats} more buyer chats a month. CartHedge pays Meta.
          </span>
          <Switch checked={whatsapp} onChange={setWhatsapp} label="Own WhatsApp number" />
        </div>
      )}
      {q?.whatsappBlocked && <p className="-mt-2 mb-4 text-note text-gold-ink">{q.whatsappBlocked}</p>}
      {q ? (
        <dl className={cn('flex flex-col gap-2 text-ui transition-opacity', isPlaceholderData && 'opacity-50')} aria-busy={isPlaceholderData}>
          {q.lines.map((l) => (
            <div key={l.description} className="flex justify-between gap-4">
              <dt className="text-mid">{l.description}</dt>
              <dd className="tnum text-hi">
                <MoneyText paise={l.gross} />
              </dd>
            </div>
          ))}
          <div className="mt-1 flex justify-between gap-4 border-t pt-3">
            <dt className="font-semibold text-hi">Total for 30 days</dt>
            <dd className="font-semibold tnum text-hi">
              <MoneyText paise={q.total} />
            </dd>
          </div>
          <p className="text-note text-low">
            {q.gstRate > 0 ? (
              <>
                Includes <MoneyText paise={q.gst} /> GST at {q.gstRate}%, on a tax invoice you can claim input credit on.
              </>
            ) : (
              'No GST is charged.'
            )}
          </p>
        </dl>
      ) : error ? (
        <p className="text-ui text-danger-ink">{error.message} Close this and try again.</p>
      ) : (
        <SkeletonRows rows={3} />
      )}
      {q && (
        <p className="mt-4 text-ui text-mid">
          Your plan then runs until <span className="font-medium text-hi">{formatDate(q.runsUntil)}</span>
          {sub.status === 'trial'
            ? ', with your free days left added on.'
            : q.carryDays < paidDays - 1
              ? `: at the new price, your ${paidDays} days left count as ${q.carryDays}.`
              : '.'}
          {!current && ` ${plan.name} features and limits start as soon as you pay.`}
          {paidDays > 1 &&
            plan.priceMonthly < sub.priceMonthly &&
            ` To use the ${sub.planName} days you paid for first, switch on ${formatDate(sub.endsAt)}.`}
        </p>
      )}
      <div className="mt-5 flex flex-wrap gap-2">
        <Button icon={<Wallet className="size-4" />} disabled={!q || isPlaceholderData || !!q.whatsappBlocked} loading={busy} onClick={() => onPay(whatsapp)}>
          {q ? `Pay ${formatPaise(q.total)}` : 'Pay'}
        </Button>
        <Button variant="ghost" onClick={onClose}>
          Not now
        </Button>
      </div>
    </Modal>
  );
}

const packKinds = [
  {
    kind: 'chats',
    title: 'More buyer chats',
    unit: 'a chat',
    about: 'Used after your plan’s chats run out. The assistant starts answering again as soon as you pay.',
  },
  {
    kind: 'offers',
    title: 'WhatsApp offer messages',
    unit: 'a message',
    about: 'For broadcasts, cart reminders and back-in-stock alerts, sent to buyers who said yes to offers. Messages WhatsApp turns down are given back.',
  },
] as const;

/** One-time packs, a row per size under what they are for. */
function Topups({ packs, gstRate, sub, buying, onBuy }: {
  packs: Pack[];
  gstRate: number;
  sub: Subscription;
  buying: string | null;
  onBuy: (pack: Pack) => void;
}) {
  // why offer messages cannot be bought yet, in the server's order (plan.TopupCheckout)
  const offersBlocked =
    sub.status === 'trial'
      ? 'Offer messages start with a paid plan.'
      : !sub.whatsappIncluded && !sub.whatsappAddon
        ? 'These leave from your own WhatsApp number. Add it to your plan first.'
        : '';
  const groups = packKinds
    .map((k) => ({ ...k, packs: packs.filter((p) => p.kind === k.kind) }))
    .filter((g) => g.packs.length > 0 && (g.kind === 'chats' ? sub.aiChats > 0 : sub.capabilities.includes('broadcasts')));
  if (sub.status === 'expired' || groups.length === 0) return null;
  return (
    <section id="topup" className="mt-8 scroll-mt-24">
      <h2 className="mb-3 text-title font-semibold text-hi">Add more</h2>
      <div className="panel divide-y overflow-hidden rounded-xl">
        {groups.map((g) => {
          const blocked = g.kind === 'offers' ? offersBlocked : '';
          return (
            <div key={g.kind} className="grid gap-x-8 gap-y-4 p-5 sm:p-6 lg:grid-cols-5">
              <div className="lg:col-span-2">
                <p className="text-ui font-semibold text-hi">{g.title}</p>
                <p className="mt-1 max-w-prose text-note text-mid">{g.about}</p>
                <p className="mt-1 text-note text-low">
                  One-time payment, valid {packValidity(g.packs[0].days)}.{gstRate > 0 && ' Prices are before GST.'}
                </p>
                {blocked && <p className="mt-2 text-note text-gold-ink">{blocked}</p>}
              </div>
              <ul className="flex flex-col gap-2 lg:col-span-3">
                {g.packs.map((p) => (
                  <li key={p.id} className="flex items-center gap-4 rounded-lg bg-field/4 py-2 pl-4 pr-2 hairline">
                    <span className="min-w-0 flex-1 text-ui font-medium tnum text-hi">
                      {p.qty.toLocaleString('en-IN')} {g.kind === 'chats' ? 'chats' : 'messages'}
                    </span>
                    <span className="text-right">
                      <MoneyText paise={p.price} className="text-ui font-semibold text-hi" />
                      <span className="block text-note text-low">
                        {formatPaise(Math.round(p.price / p.qty))} {g.unit}
                      </span>
                    </span>
                    <Button size="sm" variant="secondary" disabled={!!blocked} loading={buying === p.id} onClick={() => onBuy(p)} aria-label={`Buy ${p.label}`}>
                      Buy
                    </Button>
                  </li>
                ))}
              </ul>
            </div>
          );
        })}
      </div>
    </section>
  );
}

export default function BillingPage() {
  const { data: info, isLoading } = useSubscriptionInfo();
  const sub = info?.subscription;
  const { data: priceList } = usePriceList();
  const plans = priceList?.plans;
  const gstRate = priceList?.gstRate ?? 0;
  const [payFor, setPayFor] = useState<Plan | null>(null);
  const [buyingPack, setBuyingPack] = useState<string | null>(null);
  const [confirmCancel, setConfirmCancel] = useState(false);
  const cancel = useCancelSubscription();
  const openRazorpay = useRazorpay();
  const { data: business } = useBusiness();
  const qc = useQueryClient();
  const [paying, setPaying] = useState<string | null>(null);
  const [customOpen, setCustomOpen] = useState(false);
  const [customMsg, setCustomMsg] = useState('');
  const [expectedOrders, setExpectedOrders] = useState('');
  // ?buy=<plan>: the seller chose a plan on the pricing page and signed up or in to pay for it
  const [params, setParams] = useSearchParams();
  const wanted = params.get('buy') ?? '';
  const buyPlan = wanted ? plans?.find((p) => p.code === wanted) : undefined;
  const dropBuy = () =>
    setParams(
      (p) => {
        p.delete('buy');
        return p;
      },
      { replace: true },
    );
  useEffect(() => {
    // a plan that is not on sale (typo, retired) is dropped without a word
    if (wanted && plans && !plans.some((p) => p.code === wanted)) {
      setParams(
        (p) => {
          p.delete('buy');
          return p;
        },
        { replace: true },
      );
    }
  }, [wanted, plans, setParams]);

  const buy = async (planCode: string, whatsapp: boolean) => {
    setPaying(planCode);
    try {
      const info = await subscriptionCheckout(planCode, whatsapp);
      const res = await openRazorpay(
        info,
        business && { name: business.ownerName, contact: business.phone, email: business.email },
      );
      await subscriptionVerify({
        razorpayOrderId: res.razorpay_order_id,
        razorpayPaymentId: res.razorpay_payment_id,
        signature: res.razorpay_signature,
      });
      qc.invalidateQueries({ queryKey: ['subscription'] });
      setPayFor(null);
      const name = plans?.find((p) => p.code === planCode)?.name ?? 'Your plan';
      toast('success', `${name} is active`, 'Its limits and features are on now. Your invoice is below.');
    } catch (e) {
      toast('error', 'Payment not completed', e instanceof Error ? e.message : undefined);
    } finally {
      setPaying(null);
    }
  };

  const buyPack = async (pack: Pack) => {
    setBuyingPack(pack.id);
    try {
      const info = await topupCheckout(pack.id);
      const res = await openRazorpay(info, business && { name: business.ownerName, contact: business.phone, email: business.email });
      await subscriptionVerify({
        razorpayOrderId: res.razorpay_order_id,
        razorpayPaymentId: res.razorpay_payment_id,
        signature: res.razorpay_signature,
      });
      qc.invalidateQueries({ queryKey: ['subscription'] });
      toast('success', `${pack.label} added`, pack.kind === 'chats' ? 'The assistant can keep answering.' : 'Ready for your next offer.');
    } catch (e) {
      toast('error', 'Payment not completed', e instanceof Error ? e.message : undefined);
    } finally {
      setBuyingPack(null);
    }
  };

  const sendCustomRequest = async () => {
    try {
      await requestCustomPlan(customMsg, Number(expectedOrders) || 0);
      toast('success', 'Request sent', 'Our team will reach out within a day.');
      setCustomOpen(false);
      setCustomMsg('');
      setExpectedOrders('');
    } catch (e) {
      toast('error', 'Could not send request', e instanceof Error ? e.message : undefined);
    }
  };

  return (
    <>
      <PageHeader title="Billing" subtitle="Your CartHedge plan, renewal and usage" />

      <div>
        {/* the current plan, with the period's usage as the one bar on the page */}
        <Card className="overflow-hidden">
          {isLoading ? (
            <div className="p-6">
              <SkeletonRows rows={2} />
            </div>
          ) : sub ? (
            <div className="grid gap-6 p-5 sm:p-6 lg:grid-cols-[1.3fr_1fr] lg:items-center">
              <div>
                <p className="text-ui font-medium text-mid">Current plan</p>
                <p className="mt-1 flex flex-wrap items-center gap-2.5 text-d3 font-semibold text-hi">
                  {sub.planName} <StatusChip status={sub.status} />
                </p>
                <p className="mt-2 text-sm text-mid">
                  <MoneyText paise={sub.priceMonthly} className="font-semibold text-hi" />
                  {gstNote(gstRate)} a month. {sub.aiChats > 0 && `${sub.aiChats.toLocaleString('en-IN')} buyer chats and `}
                  {sub.orderQuota.toLocaleString('en-IN')} orders included, then <MoneyText paise={sub.perOrderFee} /> an extra order
                  {sub.whatsappIncluded ? '. Own WhatsApp number included.' : sub.whatsappAddon ? ', with your own WhatsApp number.' : '.'}
                </p>
                <p className="mt-1 text-note text-low">
                  {sub.status === 'expired' ? 'Ended on' : sub.status === 'trial' ? 'Trial ends' : sub.status === 'cancelled' ? 'Access till' : 'Renews by'}{' '}
                  {formatDate(sub.endsAt)}
                  {sub.status !== 'expired' && `, ${daysLeft(sub.endsAt)} ${daysLeft(sub.endsAt) === 1 ? 'day' : 'days'} left`}
                </p>
                {info?.renewal && sub.status !== 'trial' && (
                  <p className="mt-4 text-ui text-mid">
                    {sub.status === 'active' ? 'Next renewal' : 'Price to renew'}{' '}
                    <MoneyText paise={info.renewal.total} className="font-semibold text-hi" />
                    {info.renewal.gst > 0 && (
                      <span className="text-low">
                        {' '}
                        (incl. <MoneyText paise={info.renewal.gst} /> GST
                        {info.renewal.overage > 0 && (
                          <>
                            , <MoneyText paise={info.renewal.overage} /> for extra orders
                          </>
                        )}
                        )
                      </span>
                    )}
                  </p>
                )}
                {sub.status === 'active' && (
                  <Button variant="dangerGhost" size="sm" className="-ml-2 mt-3" onClick={() => setConfirmCancel(true)}>
                    Cancel renewal
                  </Button>
                )}
              </div>
              <div className="rounded-xl bg-field/4 p-4 hairline">
                <UsageMeters sub={sub} info={info} />
              </div>
            </div>
          ) : (
            <p className="p-6 text-sm text-mid">No subscription found. Pick a plan below.</p>
          )}
          {sub && sub.status !== 'expired' && (
            <AutopayRow planCode={sub.autopayPlan || sub.planCode} planName={sub.planName} endsAt={sub.endsAt} state={sub.autopay} />
          )}
        </Card>

        {sub && priceList && (
          <Topups packs={priceList.packs} gstRate={gstRate} sub={sub} buying={buyingPack} onBuy={buyPack} />
        )}

        <h2 className="mb-3 mt-8 text-title font-semibold text-hi">Plans</h2>
        {sub?.autopay === 'active' && (
          <p className="mb-3 text-note text-mid">Autopay renews your plan by itself. Turn it off above to switch plan or change the WhatsApp add-on.</p>
        )}
        <div className="panel grid overflow-hidden rounded-xl md:grid-cols-2 xl:grid-cols-4">
          {plans
            ?.filter((p) => !p.isCustom)
            .map((plan) => {
              const current = sub?.planCode === plan.code;
              const locked = sub?.autopay === 'active';
              const includesWhatsApp = plan.capabilities.includes('waManaged');
              return (
                <div key={plan.code} className={cn('relative flex flex-col p-5 rule-br sm:p-6', current && 'bg-jade-500/6')}>
                  {current && <span aria-hidden className="absolute inset-x-0 top-0 h-0.5 bg-jade-500" />}
                  <p className="flex items-center justify-between text-title font-semibold tracking-snug text-hi">
                    {plan.name}
                    {current && <Badge tone="jade">Current</Badge>}
                  </p>
                  <p className="mt-3">
                    <span className="block text-figure font-semibold leading-none tracking-tightest tnum text-hi">
                      {formatPaise(plan.priceMonthly)}
                    </span>
                    <span className="mt-1 block text-sm text-low">{gstRate > 0 && '+ GST '}/month</span>
                  </p>
                  <p className="mt-1.5 text-note text-low">
                    {plan.orderQuota.toLocaleString('en-IN')} orders, then {formatPaise(plan.perOrderFee)} an extra order
                  </p>
                  {priceList && (
                    <p className="mt-1 text-note text-low">
                      {includesWhatsApp
                        ? 'Own WhatsApp number included'
                        : `Own WhatsApp number +${formatPaise(priceList.whatsappAddon)}`}
                    </p>
                  )}
                  <ul className="mt-4 flex flex-1 flex-col gap-2 border-t pt-4">
                    {plan.features.map((f) => (
                      <li key={f} className="flex items-start gap-2 text-pretty text-ui leading-snug text-mid">
                        <Check className="mt-0.5 size-3.5 shrink-0 text-jade-ink" strokeWidth={2.5} aria-hidden /> {f}
                      </li>
                    ))}
                  </ul>
                  <Button
                    className="mt-5 w-full xl:w-auto xl:self-start xl:px-8"
                    variant={current ? 'secondary' : 'primary'}
                    loading={paying === plan.code}
                    disabled={!sub || locked}
                    icon={<Wallet className="size-4" />}
                    onClick={() => setPayFor(plan)}
                  >
                    {sub?.status === 'trial' ? 'Subscribe' : current ? 'Renew' : 'Switch'}
                  </Button>
                </div>
              );
            })}
        </div>
        <p className="mt-2 text-xs text-low">
          {sub?.autopay !== 'active' &&
            'A new plan starts the moment you pay, with its own features and limits. Days left carry over: free days in full, paid days at the new plan’s price when it is higher. On a smaller plan, the logins you added last wait until there is room.'}
          {gstRate > 0 && ' Prices are before GST; every payment comes with a GST invoice.'}
        </p>

        <button
          onClick={() => setCustomOpen(true)}
          className="mt-4 flex w-full items-center gap-3.5 rounded-xl bg-gold-400/7 p-4 text-left ring-1 ring-inset ring-gold-400/25 transition-colors hover:bg-gold-400/10"
        >
          <span className="flex size-10 shrink-0 items-center justify-center rounded-full bg-gold-400/15 text-gold-ink">
            <MessageSquarePlus className="size-5" />
          </span>
          <span className="flex-1">
            <span className="block text-sm font-semibold text-hi">Need a custom plan?</span>
            <span className="text-ui text-mid">High volume, special quotas or negotiated pricing. Tell us your numbers.</span>
          </span>
          <ArrowUpRight className="size-4 text-gold-ink" aria-hidden />
        </button>

        <BillingHistory />
      </div>

      {(payFor ?? buyPlan) && sub && (
        <PayModal
          plan={(payFor ?? buyPlan)!}
          sub={sub}
          addonPrice={priceList?.whatsappAddon ?? 0}
          addonChats={priceList?.whatsappAddonChats ?? 0}
          busy={!!paying}
          onClose={() => {
            setPayFor(null);
            dropBuy();
          }}
          onPay={(whatsapp) => {
            const plan = (payFor ?? buyPlan)!;
            setPayFor(plan); // keeps the dialog up while the ?buy= link is dropped
            dropBuy();
            buy(plan.code, whatsapp);
          }}
        />
      )}

      {sub && (
        <Modal open={confirmCancel} onClose={() => setConfirmCancel(false)} title="Cancel renewal?">
          <p className="text-ui text-mid">
            Your plan stays on until <span className="font-medium text-hi">{formatDate(sub.endsAt)}</span>. After that the store
            pauses; nothing is deleted, and you can renew from this page any time.
            {sub.autopay === 'active' && ' Autopay stops too.'}
          </p>
          <div className="mt-5 flex flex-wrap gap-2">
            <Button
              variant="danger"
              loading={cancel.isPending}
              onClick={() =>
                cancel.mutate(undefined, {
                  onSuccess: () => {
                    setConfirmCancel(false);
                    toast('info', 'Renewal cancelled', `You keep access until ${formatDate(sub.endsAt)}.`);
                  },
                  onError: (e) => toast('error', 'Could not cancel', e.message),
                })
              }
            >
              Cancel renewal
            </Button>
            <Button variant="ghost" onClick={() => setConfirmCancel(false)}>
              Keep my plan
            </Button>
          </div>
        </Modal>
      )}

      <Modal open={customOpen} onClose={() => setCustomOpen(false)} title="Request a custom plan">
        <div className="flex flex-col gap-4">
          <Field label="Expected orders a month">
            <Input inputMode="numeric" placeholder="2000" value={expectedOrders} onChange={(e) => setExpectedOrders(e.target.value.replace(/\D/g, ''))} />
          </Field>
          <Field label="What do you need?">
            <Textarea
              rows={4}
              placeholder="We do about 2000 orders a month across two Instagram pages and need multi-page support"
              value={customMsg}
              onChange={(e) => setCustomMsg(e.target.value)}
            />
          </Field>
          <Button size="lg" onClick={sendCustomRequest} disabled={customMsg.length < 10}>
            Send request
          </Button>
        </div>
      </Modal>
    </>
  );
}
