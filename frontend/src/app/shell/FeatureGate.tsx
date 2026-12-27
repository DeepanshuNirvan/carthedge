import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { Lock } from 'lucide-react';
import { useCan } from '@/api/plans';
import { useAccess } from '@/api/team';
import type { Capability } from '@/api/types';
import { capabilityLabels } from '@/strings/capabilities';
import { Card } from '@/ui/Card';
import { Skeleton } from '@/ui/Skeleton';
import { buttonLink } from '@/ui/buttonLink';
import { BulbString } from '@/ui/BulbString';
import { cn } from '@/lib/cn';

/**
 * Plan gate for a whole screen. The API refuses these routes anyway — this is
 * the seller-facing half, so a locked feature reads as an upsell instead of an
 * error toast.
 */
export function FeatureGate({ capability, children }: { capability: Capability; children: ReactNode }) {
  const { allowed, planName, isLoading } = useCan(capability);
  const { admin } = useAccess();
  if (isLoading) return <Skeleton className="h-64" />;
  if (allowed) return <>{children}</>;

  const meta = capabilityLabels[capability];
  return (
    <Card className="mx-auto mt-6 flex max-w-lg flex-col items-center p-6 text-center sm:mt-12 sm:p-10">
      <span className="grid size-14 place-items-center rounded-full bg-gold-400/14 text-gold-ink">
        <Lock className="size-6" aria-hidden />
      </span>
      <BulbString count={5} className="mt-4" />
      <h2 className="mt-4 text-d4 font-semibold text-hi">{meta.label} is not on {admin ? 'your' : 'the shop\'s'} plan</h2>
      <p className="mt-2 text-sm leading-relaxed text-mid">
        {meta.blurb}.{' '}
        {admin
          ? `${planName ? `Your ${planName} plan does not include it, ` : ''}upgrade to switch it on right away.`
          : 'Ask the shop owner if you need it for your work.'}
      </p>
      {admin && (
        <Link to="/app/billing" className={cn('mt-6', buttonLink('primary'))}>
          See plans
        </Link>
      )}
    </Card>
  );
}

/** Inline variant for a single control inside an otherwise-allowed screen. */
export function useFeatureLock(capability: Capability) {
  const { allowed } = useCan(capability);
  return {
    allowed,
    lockProps: allowed
      ? {}
      : { disabled: true, title: `${capabilityLabels[capability].label} needs a higher plan` },
  };
}
