import type { ReactNode } from 'react';
import type { PlanQuote, Subscription } from '@/api/types';
import { Link } from 'react-router-dom';
import { formatDate } from '@/lib/date';
import { cn } from '@/lib/cn';
import { MoneyText } from '@/ui/MoneyText';
import { Progress } from '@/ui/Progress';

type Overage = { overageOrders: number; overageFee: number; renewal?: PlanQuote };

const fmt = (n: number) => n.toLocaleString('en-IN');

/** One meter: a label, "used of allowance", and the bar. Past the line it turns gold. */
function Meter({ label, unit, used, of, note, warn, clamp }: {
  label: string;
  unit: string;
  used: number;
  of: number;
  note?: ReactNode;
  warn?: boolean;
  clamp?: boolean;
}) {
  if (of <= 0) return null; // no quota on this plan: nothing to measure against
  const over = used >= of;
  const shown = clamp ? Math.min(used, of) : used;
  return (
    <div>
      <div className="flex items-baseline justify-between gap-3 text-ui">
        <span className="text-mid">{label}</span>
        <span className={cn('whitespace-nowrap font-semibold tnum', over || warn ? 'text-gold-ink' : 'text-hi')}>
          {fmt(shown)} <span className="font-normal text-low">of {fmt(of)}</span>
          {warn && !over && <span className="ml-1.5 text-note font-medium">80%+</span>}
        </span>
      </div>
      <Progress
        className="mt-2"
        value={used}
        max={of}
        tone={over ? 'gold' : 'jade'}
        label={label}
        valueText={`${fmt(shown)} of ${fmt(of)} ${unit}${used > of && !clamp ? `, ${fmt(used - of)} over` : ''}`}
      />
      {note && <p className="mt-1.5 text-note text-low">{note}</p>}
    </div>
  );
}

/**
 * The period's usage as the server counts it: orders since the period began
 * (extra ones are billed on these), buyer chats the assistant answered, bought
 * chats left and WhatsApp offer messages left.
 */
export function UsageMeters({ sub, info, compact, className }: { sub: Subscription; info?: Overage; compact?: boolean; className?: string }) {
  return (
    <div className={className ?? 'flex flex-col gap-4'}>
      <Meter
        label="Orders this period"
        unit="orders"
        used={sub.ordersUsed}
        of={sub.orderQuota}
        warn={sub.ordersUsed * 5 >= sub.orderQuota * 4}
        note={
          info && info.overageOrders > 0 ? (
            <span className="text-gold-ink">
              {fmt(info.overageOrders)} extra: <MoneyText paise={info.overageFee} className="font-semibold" />
              {!!info.renewal?.gstRate && ' plus GST'} at renewal.
            </span>
          ) : compact ? undefined : (
            'Every order your store takes counts, except cancelled ones and exchange replacements.'
          )
        }
      />
      {sub.aiChats > 0 && (
        <Meter
          label="Buyer chats this period"
          unit="buyer chats"
          clamp
          used={sub.aiChatsUsed}
          of={sub.aiChats}
          warn={sub.aiChatsUsed * 5 >= sub.aiChats * 4 && sub.aiChatsExtra === 0}
          note={
            sub.aiStopped ? (
              <span className="text-gold-ink">
                {sub.aiDraftsStopped
                  ? 'Chats used up: the assistant no longer answers or drafts orders in new chats. '
                  : 'Chats used up: new chats get no AI reply, only an order draft for you to approve. '}
                <Link to="/app/billing#topup" className="font-semibold underline underline-offset-2">
                  Add chats
                </Link>
              </span>
            ) : sub.aiChatsExtra > 0 ? (
              `${fmt(sub.aiChatsExtra)} bought ${sub.aiChatsExtra === 1 ? 'chat' : 'chats'} left, used after the plan's.`
            ) : compact ? undefined : (
              'One buyer, up to 12 AI replies in 3 days. A longer chat counts as two. Replies you type are free.'
            )
          }
        />
      )}
      {sub.waCredits > 0 && !compact && (
        <div className="flex items-baseline justify-between gap-3 text-ui">
          <span className="text-mid">WhatsApp offer messages left</span>
          <span className="font-semibold tnum text-hi">{fmt(sub.waCredits)}</span>
        </div>
      )}
      {!compact && (
        <p className="text-note text-low">
          {sub.status === 'expired'
            ? 'Counts start again when your plan renews.'
            : `${sub.status === 'trial' ? 'Trial usage. ' : ''}Counts start again on ${formatDate(sub.resetsAt)}.`}
        </p>
      )}
    </div>
  );
}
