import { useRef } from 'react';
import { Link } from 'react-router-dom';
import { useInView } from 'framer-motion';
import { ArrowRight, Check } from 'lucide-react';
import { pricing } from '@/strings/marketing';
import { usePriceList } from '@/api/plans';
import type { Pack, PriceList } from '@/api/types';
import { formatPaise } from '@/lib/money';
import { buttonLink } from '@/ui/buttonLink';
import { Skeleton } from '@/ui/Skeleton';
import { Tilt } from '@/ui/Tilt';
import { packValidity } from '@/lib/packs';
import { cn } from '@/lib/cn';
import { Reveal, SectionHead } from '../Section';

// live prices from GET /api/v1/plans (before GST); static fallback keeps the page whole offline
const fallback: PriceList = {
  gstRate: 18,
  whatsappAddon: 69900,
  whatsappAddonChats: 50,
  packs: [
    { id: 'chats50', kind: 'chats', qty: 50, days: 365, price: 29900, label: '50 buyer chats' },
    { id: 'chats200', kind: 'chats', qty: 200, days: 365, price: 99900, label: '200 buyer chats' },
    { id: 'chats500', kind: 'chats', qty: 500, days: 365, price: 244900, label: '500 buyer chats' },
  ],
  plans: [
    { code: 'starter', name: 'Starter', priceMonthly: 79900, orderQuota: 150, perOrderFee: 200, aiChats: 100, features: ['100 buyer chats answered by AI', '150 orders a month', 'Instagram DMs in Hindi, Hinglish and English', 'Store page, share links and order board', 'COD confirmation and order updates on WhatsApp', 'GST invoices, returns and customer list', 'A free view-only login for your CA'], capabilities: [], isCustom: false, id: 'starter' },
    { code: 'growth', name: 'Growth', priceMonthly: 149900, orderQuota: 400, perOrderFee: 200, aiChats: 300, features: ['Everything in Starter', '300 buyer chats answered by AI', '400 orders a month', 'Coupon codes with limits', 'AI tells buyers about your live offers', 'Lists of buyers who left at checkout or want a restock', '2 helper logins: you choose what each one sees', 'Activity log: who did what'], capabilities: [], isCustom: false, id: 'growth' },
    { code: 'scale', name: 'Scale', priceMonthly: 299900, orderQuota: 800, perOrderFee: 200, aiChats: 500, features: ['Everything in Growth', '500 buyer chats answered by AI', '800 orders a month', 'Your own WhatsApp number included', 'A second admin and 4 helper logins'], capabilities: ['waManaged'], isCustom: false, id: 'scale' },
    { code: 'pro', name: 'Pro', priceMonthly: 449900, orderQuota: 1500, perOrderFee: 200, aiChats: 800, features: ['Everything in Scale', '800 buyer chats answered by AI', '1,500 orders a month', 'A second admin and 8 helper logins', 'Priority support'], capabilities: ['waManaged'], isCustom: false, id: 'pro' },
  ],
};

const n = (v: number) => v.toLocaleString('en-IN');
/** A month's price as a day's, in whole rupees, GST in when it applies. */
const perDay = (paise: number, gstRate: number) => `₹${n(Math.round((paise * (1 + gstRate / 100)) / 100 / 30))}`;

// Every public plan is shown (one an admin adds must not vanish);
// the slab splits into as many columns as there are plans, up to four.
const columnsFor = (count: number) =>
  ({ 1: 'md:grid-cols-1', 2: 'md:grid-cols-2', 3: 'md:grid-cols-3' })[count] ?? 'md:grid-cols-2 xl:grid-cols-4';

/** What the plan stands in for, struck through one after another as it scrolls in. */
function Replaces() {
  const ref = useRef<HTMLParagraphElement>(null);
  const inView = useInView(ref, { once: true, margin: '-80px' });
  return (
    <Reveal className="mb-10 sm:mb-12">
      <p ref={ref} className="max-w-[60ch] text-base leading-relaxed text-mid sm:text-lg">
        <span className="font-medium text-hi">{pricing.replacesLead} </span>
        {pricing.replaces.map((r, i) => (
          <span key={r}>
            <span
              className={cn('whitespace-nowrap', inView && 'strike-out')}
              style={{ ['--strike-delay' as string]: `${300 + i * 160}ms` }}
            >
              {r}
            </span>
            {i < pricing.replaces.length - 2 ? ', ' : i === pricing.replaces.length - 2 ? ' and ' : '.'}
          </span>
        ))}
      </p>
    </Reveal>
  );
}

export function Pricing() {
  const { data, isLoading } = usePriceList();
  const list = data ?? fallback;
  const plans = list.plans.filter((p) => !p.isCustom);
  const gst = pricing.plusGst(list.gstRate);
  const withGst = (paise: number) => `${formatPaise(paise)}${gst ? ` ${gst}` : ''}`;
  // "50 for ₹299, 200 for ₹999": every size of one kind, with how long it lasts
  const packLine = (kind: Pack['kind']) => {
    const sizes = list.packs.filter((p) => p.kind === kind);
    if (sizes.length === 0) return null;
    return pricing.addons[kind](sizes.map((p) => pricing.addons.size(n(p.qty), formatPaise(p.price))).join(', '), packValidity(sizes[0].days));
  };
  const addons = [pricing.addons.whatsapp(withGst(list.whatsappAddon), list.whatsappAddonChats), packLine('chats'), packLine('offers')].filter(
    (l): l is string => !!l,
  );

  return (
    <section id="pricing" className="relative mx-auto w-full max-w-6xl px-5 py-12 sm:px-8 sm:py-20">
      <SectionHead title={pricing.title} sub={pricing.sub} className="mb-6 sm:mb-8" />
      <Replaces />

      <Reveal>
        <div className="glass sheen overflow-hidden rounded-xl">
          {isLoading && !data ? (
            <div className={cn('grid gap-px', columnsFor(4))}>
              {Array.from({ length: 4 }, (_, i) => (
                <div key={i} className="space-y-4 p-7">
                  <Skeleton className="h-4 w-20 rounded-full" />
                  <Skeleton className="h-10 w-32 rounded-full" />
                  <Skeleton className="h-3 w-full rounded-full" />
                  <Skeleton className="h-3 w-4/5 rounded-full" />
                </div>
              ))}
            </div>
          ) : (
            <div className={cn('grid', columnsFor(plans.length))}>
              {plans.map((plan) => {
                const popular = plan.code === 'growth';
                return (
                  <article
                    key={plan.code}
                    className={cn('relative flex flex-col p-6 rule-br sm:p-7', popular && 'bg-bulb/6')}
                  >
                    {popular && (
                      <span aria-hidden className="absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-bulb/80 to-transparent" />
                    )}
                    <div className="flex items-center justify-between gap-2">
                      <h3 className="text-title font-semibold tracking-snug text-hi">{plan.name}</h3>
                      {popular && (
                        <span className="flex items-center gap-1.5 text-note font-medium text-gold-ink">
                          <span className="bulb size-1.5" data-lit="true" />
                          {pricing.popular}
                        </span>
                      )}
                    </div>
                    <p className="mt-4">
                      <span className="block text-figure font-semibold tnum text-hi">{formatPaise(plan.priceMonthly)}</span>
                      <span className="text-sm text-low">
                        {gst && `${gst} `}
                        {pricing.perMonth}
                      </span>
                    </p>
                    <p className="mt-1 text-note text-mid">{pricing.perDay(perDay(plan.priceMonthly, list.gstRate), list.gstRate > 0)}</p>
                    <p className="mt-2 text-note text-low">
                      {pricing.quotaNote(n(plan.orderQuota), formatPaise(plan.perOrderFee))}
                    </p>
                    <p className="mt-1 text-note text-low">
                      {pricing.ownNumber(`+${formatPaise(list.whatsappAddon)}`, plan.capabilities.includes('waManaged'))}
                    </p>
                    <ul className="mt-6 flex flex-col gap-2.5 border-t pt-5">
                      {plan.features.map((f) => (
                        <li key={f} className="flex items-start gap-2.5 text-pretty text-ui leading-snug text-mid">
                          <Check className="mt-0.5 size-4 shrink-0 text-jade-ink" strokeWidth={2.4} aria-hidden />
                          {f}
                        </li>
                      ))}
                    </ul>
                    <div className="mt-auto pt-8">
                      {popular ? (
                        <Tilt className="w-full">
                          <Link to="/app/register" className={cn(buttonLink('primary'), 'w-full')}>
                            {pricing.cta}
                          </Link>
                        </Tilt>
                      ) : (
                        <Link to="/app/register" className={cn(buttonLink('secondary'), 'w-full')}>
                          {pricing.cta}
                        </Link>
                      )}
                      {/* skip the trial: account first, then this plan's checkout in Billing */}
                      <Link
                        to={`/app/register?plan=${encodeURIComponent(plan.code)}`}
                        className="mx-auto mt-1 flex min-h-11 w-fit items-center text-note font-medium text-mid transition-colors hover:text-hi"
                      >
                        {pricing.buyNow(plan.name)}
                      </Link>
                    </div>
                  </article>
                );
              })}
            </div>
          )}

          {/* the one new word on this page, explained where it is first counted */}
          <div className="border-t bg-jade-500/6 px-6 py-6 sm:px-7">
            <p className="text-title font-semibold tracking-snug text-hi">{pricing.chatTitle}</p>
            <p className="mt-1.5 max-w-prose text-ui text-mid">{pricing.chatCopy}</p>
            <p className="mt-1.5 max-w-prose text-note text-low">{pricing.aiOut}</p>
          </div>

          {/* the extras, priced in the open: nothing a seller meets later is a surprise */}
          <div className="grid gap-6 border-t px-6 py-6 sm:px-7 md:grid-cols-5">
            <div className="md:col-span-3">
              <p className="text-title font-semibold tracking-snug text-hi">{pricing.addonsTitle}</p>
              <ul className="mt-3 flex flex-col gap-2">
                {addons.map((line) => (
                  <li key={line} className="flex items-start gap-2.5 text-ui leading-snug text-mid">
                    <span className="bulb mt-1.5 size-1.5 shrink-0" data-lit="true" aria-hidden />
                    {line}
                  </li>
                ))}
              </ul>
            </div>
            <ul className="flex flex-col gap-2 md:col-span-2 md:border-l md:pl-6">
              {pricing.promises.map((p) => (
                <li key={p} className="flex items-start gap-2.5 text-ui font-medium leading-snug text-hi">
                  <Check className="mt-0.5 size-4 shrink-0 text-jade-ink" strokeWidth={2.4} aria-hidden />
                  {p}
                </li>
              ))}
              {list.gstRate > 0 && <li className="text-note text-low">{pricing.gstNote(list.gstRate)}</li>}
            </ul>
          </div>

          <div className="flex flex-col gap-4 border-t px-6 py-5 sm:flex-row sm:items-center sm:justify-between sm:px-7">
            <div>
              <p className="text-title font-semibold tracking-snug text-hi">{pricing.custom.title}</p>
              <p className="mt-0.5 text-sm text-mid">{pricing.custom.copy}</p>
            </div>
            <Link to="/contact" className={cn(buttonLink('ghost'), 'shrink-0 self-start text-gold-ink sm:self-auto')}>
              {pricing.custom.cta}
              <ArrowRight className="size-4" aria-hidden />
            </Link>
          </div>
        </div>
      </Reveal>
    </section>
  );
}
