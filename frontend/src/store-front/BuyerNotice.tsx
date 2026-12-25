import type { ReactNode } from 'react';
import { MessageCircle, Store, WifiOff } from 'lucide-react';
import { unanswered } from '@/api/http';
import { Seo } from '@/lib/seo';
import { whatsappHref } from '@/lib/validators';
import { Wordmark } from '@/marketing/Wordmark';
import { Avatar } from '@/ui/Avatar';
import { Button } from '@/ui/Button';
import { buttonLink } from '@/ui/buttonLink';
import { EmptyState } from '@/ui/EmptyState';
import { LaneGround } from '@/ui/LaneGround';
import { ThemeToggle } from '@/ui/ThemeToggle';

/**
 * A buyer page that cannot go on (an expired link, a paused store, a broken
 * confirm link). It still says whose shop this is and offers the one step that
 * helps, so the buyer is never left on a blank screen. Given the failed
 * request, it tells a dropped connection apart from a page that is really gone.
 */
export function BuyerNotice({
  business,
  icon,
  title,
  message,
  actions,
  failed,
}: {
  business?: { name: string; logoUrl?: string } | null;
  icon: ReactNode;
  title: string;
  message: string;
  actions?: ReactNode;
  failed?: { error: unknown; refetch: () => void };
}) {
  if (failed && unanswered(failed.error)) {
    icon = <WifiOff className="size-5" />;
    title = 'This page did not load';
    message = 'Check your internet connection and try again.';
    actions = <Button onClick={() => failed.refetch()}>Try again</Button>;
  }
  return (
    <div className="flex min-h-dvh flex-col">
      <Seo
        title={business ? `${title} | ${business.name}` : `${title} | CartHedge`}
        description={message}
        noIndex
      />
      <LaneGround />
      <header className="glass-bar sticky top-0 z-30 shadow-[0_1px_0_rgb(var(--line)/var(--line-a))]">
        <div className="mx-auto flex w-full max-w-lg items-center gap-3 px-4 pb-3 pt-[calc(0.75rem+env(safe-area-inset-top))]">
          {business ? (
            <>
              <Avatar name={business.name} src={business.logoUrl || undefined} className="size-10" />
              <p className="min-w-0 flex-1 truncate text-[15px] font-semibold tracking-snug text-hi">{business.name}</p>
            </>
          ) : (
            <span className="flex-1">
              <Wordmark />
            </span>
          )}
          <ThemeToggle />
        </div>
      </header>
      <main className="flex flex-1 items-center justify-center px-4 pb-[calc(3rem+env(safe-area-inset-bottom))]">
        <EmptyState
          titleAs="h1"
          icon={icon}
          title={title}
          message={message}
          action={
            actions && <div className="flex w-full max-w-xs flex-col gap-2.5 sm:max-w-none sm:flex-row sm:justify-center">{actions}</div>
          }
        />
      </main>
    </div>
  );
}

/** Every page of a shop whose plan has lapsed: nothing can be ordered there until the seller renews. */
export function StorePaused({ business }: { business: { name: string; logoUrl?: string; whatsapp: string } }) {
  return (
    <BuyerNotice
      business={business}
      icon={<Store className="size-5" />}
      title="This store is taking a short break"
      message={`${business.name} is temporarily not accepting orders. Check back soon.`}
      actions={
        business.whatsapp && (
          <a href={whatsappHref(business.whatsapp)} target="_blank" rel="noreferrer" className={buttonLink('secondary')}>
            <MessageCircle className="size-4" aria-hidden /> Chat on WhatsApp
          </a>
        )
      }
    />
  );
}
