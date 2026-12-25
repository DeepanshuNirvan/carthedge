import type { ReactNode } from 'react';
import type { PlanQuote, Subscription } from '@/api/types';
import { Link } from 'react-router-dom';
import { formatDate } from '@/lib/date';
import { cn } from '@/lib/cn';
import { MoneyText } from '@/ui/MoneyText';
import { Progress } from '@/ui/Progress';

type Overage = { overageOrders: number; overageFee: number; overageCap: number; overageCapped: boolean; renewal?: PlanQuote };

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
 * (overage is billed on these), AI replies (an answer sent is 1, a chat read
 * into a draft ½), bought replies left and WhatsApp offer messages left.
 */
export function UsageMeters({ sub, info, compact, className }: { sub: Subscription; info?: Overage; compact?: boolean; className?: string }) {
  const aiLeft = sub.aiReplies > 0 ? Math.max(0, sub.aiReplies - sub.aiRepliesUsed) + sub.aiExtra : 0;
  const offers = sub.capabilities.includes('broadcasts') || sub.capabilities.includes('recovery');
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
              {fmt(info.overageOrders)} over the quota: <MoneyText paise={info.overageFee} className="font-semibold" />
              {info.overageCapped && ' (capped, never more than the next plan up)'}
              {!!info.renewal?.gstRate && ' plus GST'} at renewal.
            </span>
          ) : compact ? undefined : (
            'Every order your store takes counts, except cancelled ones and exchange replacements.'
          )
        }
      />
      {sub.aiReplies > 0 && (
        <Meter
          label="AI replies this period"
          unit="AI replies"
          clamp
          used={sub.aiRepliesUsed}
          of={sub.aiReplies}
          warn={sub.aiRepliesUsed * 5 >= sub.aiReplies * 4 && sub.aiExtra === 0}
          note={
            sub.aiStopped ? (
              <span className="text-gold-ink">
                {sub.aiDraftsStopped
                  ? 'The assistant has stopped answering and drafting. '
                  : 'Replies used up: the assistant now only drafts orders for you to approve. '}
                <Link to="/app/billing#topup" className="font-semibold underline underline-offset-2">
                  Add 500 replies
                </Link>
              </span>
            ) : sub.aiExtra > 0 ? (
              <>
                {fmt(sub.aiExtra)} bought replies left, used after the plan's. {fmt(aiLeft)} in all.
              </>
            ) : compact ? undefined : (
              'Each answer the assistant sends a buyer counts as one reply. Turning a chat into an order draft counts as half.'
            )
          }
        />
      )}
      {offers && !compact && (
        <div className="flex items-baseline justify-between gap-3 text-ui">
          <span className="text-mid">WhatsApp offer messages left</span>
          <span className={cn('font-semibold tnum', sub.waCredits > 0 ? 'text-hi' : 'text-low')}>{fmt(sub.waCredits)}</span>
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
