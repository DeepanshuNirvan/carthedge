import { Link } from 'react-router-dom';
import { motion, useSpring, useTransform } from 'framer-motion';
import { useEffect } from 'react';
import { AlertTriangle, ArrowUpRight, ClipboardList, KanbanSquare, Link2, Repeat, ShieldCheck } from 'lucide-react';
import { minCodOutcomes, useDashboard, useSales, useTopProducts } from '@/api/analytics';
import { useOrders } from '@/api/orders';
import { useBusiness } from '@/api/business';
import { useAccess } from '@/api/team';
import { useEnquiries } from '@/api/enquiries';
import { takesEnquiries } from '@/lib/catalog';
import { initials } from '@/lib/initials';
import { useSubscriptionInfo } from '@/api/plans';
import { useAuth } from '@/store/auth';
import { formatPaise, formatRupees } from '@/lib/money';
import { daysLeft, timeAgo } from '@/lib/date';
import { cn } from '@/lib/cn';
import { PageHeader } from '../shell/PageHeader';
import { useNav } from '../shell/nav';
import { SalesAreaChart, TopProductsChart } from '../analytics/charts';
import { Card, CardHeader } from '@/ui/Card';
import { MoneyText } from '@/ui/MoneyText';
import { StatusChip } from '@/ui/Badge';
import { UsageMeters } from '../billing/UsageMeters';
import { Skeleton, SkeletonRows } from '@/ui/Skeleton';
import { EmptyState } from '@/ui/EmptyState';
import { buttonLink } from '@/ui/buttonLink';

function Rupees({ paise, whole }: { paise: number; whole?: boolean }) {
  const spring = useSpring(0, { stiffness: 70, damping: 20 });
  useEffect(() => spring.set(paise), [paise, spring]);
  const text = useTransform(spring, (v) => (whole ? formatRupees(v) : formatPaise(Math.round(v))));
  return <motion.span className="tnum">{text}</motion.span>;
}

/** Money kept from refused COD deliveries this month, with the rate against baseline. */
function RtoMeter() {
  const { data, isLoading } = useDashboard();
  const meter = data?.rtoMeter;
  const baseline = meter?.baselinePercent ?? 30;
  const actual = meter?.actualPercent ?? 0;
  const outcomes = meter?.codOutcomes ?? 0;
  const enoughData = outcomes >= minCodOutcomes;
  const improved = actual <= baseline;

  return (
    <Card className="flex flex-col p-5">
      <div className="flex items-center justify-between gap-2">
        <p className="flex items-center gap-2 text-[13px] font-medium text-mid">
          <ShieldCheck className="size-4 text-gold-ink" aria-hidden /> Kept from refused COD this month
        </p>
      </div>
      {isLoading ? (
        <Skeleton className="mt-3 h-10 w-40 rounded-full" />
      ) : (
        <p className="mt-2 text-[2.25rem] font-semibold leading-none tracking-tightest text-gold-ink">
          {/* an estimate (baseline rate x COD value), so whole rupees: paise would be false precision */}
          <Rupees paise={meter?.savedThisMonth ?? 0} whole />
        </p>
      )}
      <div className="mt-5 space-y-3">
        <div>
          <div className="flex justify-between text-xs text-mid">
            <span>Refusals before</span>
            <span className="tnum text-danger-ink">{baseline}%</span>
          </div>
          <div className="mt-1.5 h-1.5 rounded-full bg-danger/70" />
        </div>
        <div>
          <div className="flex justify-between text-xs text-mid">
            <span>Yours this month</span>
            <span className={cn('tnum', !enoughData ? 'text-low' : improved ? 'text-jade-ink' : 'text-danger-ink')}>
              {enoughData ? `${actual}%` : 'Measuring'}
            </span>
          </div>
          {/* an empty track until the rate means something: one refused parcel is not a 100% bar */}
          <div className="mt-1.5 h-1.5 rounded-full bg-field/9">
            {enoughData && (
              <motion.div
                className={cn('h-full rounded-full', improved ? 'bg-jade-500' : 'bg-danger')}
                initial={{ width: 0 }}
                animate={{ width: `${baseline > 0 ? Math.max(3, Math.min((actual / baseline) * 100, 100)) : 0}%` }}
                transition={{ duration: 0.9, ease: [0.16, 1, 0.3, 1] }}
              />
            )}
          </div>
        </div>
      </div>
      <p className="mt-4 text-xs leading-relaxed text-low">
        {enoughData
          ? `${outcomes} COD deliveries settled this month.`
          : `${outcomes} of ${minCodOutcomes} COD deliveries settled. The rate shows once there is enough to trust.`}
      </p>
    </Card>
  );
}

function NeedsYou() {
  const { data: dash, isLoading } = useDashboard();
  const { data: business } = useBusiness();
  const { can } = useAccess();
  const { groups } = useNav();
  const enquiring = takesEnquiries(business?.sells) && can('chats');
  const { data: enquiries } = useEnquiries('new', enquiring);
  const waiting = enquiries?.counts.new ?? 0;
  const seesOrders = can('orders', 'payments');
  const jobs = [
    // a business that takes enquiries sees them first: a waiting buyer is asking others too
    ...(enquiring
      ? [
          {
            to: '/app/enquiries',
            icon: ClipboardList,
            label: 'New enquiries',
            hint: 'Waiting for your reply',
            value: waiting,
            tone: waiting > 0 ? 'text-gold-ink' : 'text-hi',
          },
        ]
      : []),
    ...(seesOrders
      ? [
          {
            to: '/app/orders',
            icon: KanbanSquare,
            label: 'Pending orders',
            hint: 'New and confirmed',
            value: dash?.pendingOrders ?? 0,
            tone: 'text-hi',
          },
        ]
      : []),
    // nothing is delivered by a services-only business, so nothing is at COD risk
    ...(business?.sells === 'services' || !seesOrders
      ? []
      : [
          {
            to: '/app/orders?show=risk',
            icon: AlertTriangle,
            label: 'COD at risk',
            hint: 'Unconfirmed or flagged',
            value: dash?.codAtRisk ?? 0,
            tone: dash && dash.codAtRisk > 0 ? 'text-danger-ink' : 'text-hi',
          },
        ]),
    ...(can('customers') && can('sales')
      ? [
          {
            to: '/app/customers',
            icon: Repeat,
            label: 'Repeat customers',
            hint: `Of ${dash?.totalCustomers ?? 0} buyers`,
            value: `${dash?.repeatRatePercent ?? 0}%`,
            tone: 'text-hi',
          },
        ]
      : []),
  ];
  // a login with none of these (a CA, a catalogue helper) starts from the pages it opens
  const rows = jobs.length
    ? jobs
    : groups
        .flatMap((g) => g.items)
        .filter((i) => i.page)
        .map((i) => ({ to: i.to, icon: i.icon, label: i.label, hint: '', value: '', tone: 'text-hi' }));
  return (
    <Card className="flex flex-col">
      <CardHeader title={jobs.length ? 'Needs you' : 'Your pages'} subtitle={jobs.length ? 'What to look at next' : undefined} />
      <ul className="mt-2 flex flex-1 flex-col divide-y px-2 pb-2">
        {rows.map((r) => (
          <li key={r.label}>
            <Link
              to={r.to}
              className="group flex items-center gap-3 rounded-md px-3 py-3.5 transition-colors hover:bg-[rgb(var(--field)/0.05)]"
            >
              <span className="flex size-9 shrink-0 items-center justify-center rounded-full bg-[rgb(var(--field)/0.07)] text-mid">
                <r.icon className="size-4" aria-hidden />
              </span>
              <span className="min-w-0 flex-1">
                <span className="block text-[14px] font-medium text-hi">{r.label}</span>
                {r.hint && <span className="block text-xs text-low">{r.hint}</span>}
              </span>
              {isLoading && jobs.length > 0 ? (
                <Skeleton className="h-6 w-10 rounded-full" />
              ) : (
                <span className={cn('text-xl font-semibold tracking-tight tnum', r.tone)}>{r.value}</span>
              )}
              <ArrowUpRight className="size-4 text-low opacity-0 transition-opacity group-hover:opacity-100" aria-hidden />
            </Link>
          </li>
        ))}
      </ul>
    </Card>
  );
}

export default function DashboardPage() {
  const { data: dash, isLoading } = useDashboard();
  const { admin, can } = useAccess();
  const seesSales = can('sales');
  const seesOrders = can('orders', 'payments');
  const { data: sales } = useSales(30, seesSales);
  const { data: topProducts } = useTopProducts(30, seesSales);
  const { data: recentOrders, isLoading: ordersLoading } = useOrders({ limit: 6 }, seesOrders);
  // the same billing-period count Billing shows (and overage is charged on), not the calendar month
  const { data: subInfo } = useSubscriptionInfo();
  const sub = admin ? subInfo?.subscription : undefined;
  const businessName = useAuth((s) => s.businessName);
  const today = new Date().toLocaleDateString('en-IN', { weekday: 'long', day: 'numeric', month: 'long' });

  return (
    <>
      <PageHeader
        title="Today"
        subtitle={businessName ? `${today} · ${businessName}` : today}
        actions={
          <>
            {can('orders', 'chats', 'catalog') && (
              <Link to="/app/links" className={buttonLink('secondary')}>
                <Link2 className="size-4" aria-hidden /> New link
              </Link>
            )}
            {seesOrders && (
              <Link to="/app/orders" className={buttonLink('primary')}>
                <KanbanSquare className="size-4" aria-hidden /> Order board
              </Link>
            )}
          </>
        }
      />

      {seesSales && (
      <div className="grid gap-4 lg:grid-cols-[1.55fr_1fr]">
        {/* today, with the month's revenue line under it */}
        <Card className="flex flex-col overflow-hidden">
          <div className="flex flex-wrap items-end justify-between gap-x-8 gap-y-4 p-5 pb-0 sm:p-6 sm:pb-0">
            <div>
              <p className="text-[13px] font-medium text-mid">Today&apos;s sales</p>
              {isLoading ? (
                <Skeleton className="mt-2 h-11 w-44 rounded-full" />
              ) : (
                <p className="mt-1 text-[2.75rem] font-semibold leading-none tracking-tightest text-hi">
                  <Rupees paise={dash?.todayRevenue ?? 0} />
                </p>
              )}
              <p className="mt-2 text-sm text-low">
                {dash?.todayOrders ?? 0} {dash?.todayOrders === 1 ? 'order' : 'orders'} today
              </p>
            </div>
            <div className="flex gap-8">
              <div>
                <p className="text-xs text-low">This month</p>
                <p className="mt-0.5 text-lg font-semibold tracking-tight text-hi">
                  <MoneyText paise={dash?.monthRevenue ?? 0} />
                </p>
              </div>
              <div>
                <p className="text-xs text-low">Orders</p>
                <p className="mt-0.5 text-lg font-semibold tracking-tight tnum text-hi">{dash?.monthOrders ?? 0}</p>
              </div>
            </div>
          </div>
          {/* the chart takes the height the row gives the card, so no gap opens above it on wide screens */}
          <div className="relative min-h-60 flex-1">
            <div className="absolute inset-0 px-2 pb-2 pt-4">
              {sales ? <SalesAreaChart series={sales} height="100%" /> : <Skeleton className="size-full" />}
            </div>
          </div>
        </Card>

        <div className="grid gap-4">
          <NeedsYou />
          <RtoMeter />
        </div>
      </div>
      )}

      {sub && (
        <Card className="mt-4 p-5">
          {/* live: refetched every minute and on every order or chat counted */}
          <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
            <Link to="/app/billing" className="-my-3 flex items-center gap-2 py-3 text-sm font-medium text-hi hover:text-jade-ink">
              <span className="bulb size-1.5" data-lit="true" aria-hidden />
              {sub.planName} plan usage
            </Link>
            <span className="text-note text-low tnum">
              {daysLeft(sub.endsAt)} {daysLeft(sub.endsAt) === 1 ? 'day' : 'days'} left in this period
            </span>
          </div>
          <UsageMeters sub={sub} info={subInfo} compact className="grid gap-5 md:grid-cols-2" />
        </Card>
      )}

      <div className={cn('grid grid-cols-1 gap-4', (seesOrders || !seesSales) && 'lg:grid-cols-[1fr_1.15fr]', seesSales && 'mt-4')}>
        {!seesSales && <NeedsYou />}
        {seesSales && (
        <Card>
          <CardHeader title="Top products" subtitle="By revenue, last 30 days" />
          <div className="p-3 pt-4">
            {topProducts && topProducts.length > 0 ? (
              <TopProductsChart products={topProducts} />
            ) : topProducts ? (
              <EmptyState title="No sales yet" message="Your best sellers will rank here." />
            ) : (
              <Skeleton className="m-2 h-60" />
            )}
          </div>
        </Card>
        )}

        {seesOrders && (
        <Card>
          <CardHeader
            title="Recent orders"
            action={
              <Link to="/app/orders" className="flex min-h-9 items-center gap-1 text-sm font-medium text-jade-ink hover:underline">
                View board <ArrowUpRight className="size-3.5" aria-hidden />
              </Link>
            }
          />
          <div className="px-2 pb-2 pt-3">
            {ordersLoading ? (
              <SkeletonRows rows={5} className="px-3" />
            ) : recentOrders && recentOrders.length > 0 ? (
              <ul className="divide-y">
                {recentOrders.map((o) => (
                  <li key={o.id}>
                    <Link
                      to={`/app/orders?order=${o.id}`}
                      className="flex items-center gap-3 rounded-md px-3 py-3 transition-colors hover:bg-field/5"
                    >
                    <span className="flex size-9 shrink-0 items-center justify-center rounded-full bg-[rgb(var(--field)/0.07)] text-[12px] font-semibold text-mid">
                      {initials(o.customerName) || '?'}
                    </span>
                    <div className="min-w-0 flex-1">
                      <p className="truncate text-sm font-medium text-hi">{o.customerName}</p>
                      <p className="truncate text-xs text-low">
                        <span className="font-mono">#{o.code}</span> · {o.items.length} item{o.items.length !== 1 && 's'},{' '}
                        {timeAgo(o.createdAt)}
                      </p>
                    </div>
                    <StatusChip status={o.status} className="hidden sm:inline-flex" />
                    <MoneyText paise={o.total} className="w-20 shrink-0 text-right text-sm font-semibold sm:w-24" />
                    </Link>
                  </li>
                ))}
              </ul>
            ) : (
              <EmptyState
                title="No orders yet"
                message="Share your store link, or connect Instagram and let the assistant start taking orders."
                action={
                  <Link to="/app/links" className={buttonLink('secondary')}>
                    Create a share link
                  </Link>
                }
              />
            )}
          </div>
        </Card>
        )}
      </div>
    </>
  );
}
