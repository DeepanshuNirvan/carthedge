import { useEffect, useState } from 'react';
import { getConsent, isOwnPage, setConsent, trackingConfigured } from '@/lib/analytics';
import { Button } from './Button';

type Subscribe = (fn: (s: { location: { pathname: string } }) => void) => () => void;

// Asks once, on CartHedge's own pages only, before any ad tag loads. Rendered
// beside the router (not inside it), so it follows navigation through subscribe.
export function ConsentBanner({ subscribe }: { subscribe: Subscribe }) {
  const [path, setPath] = useState(location.pathname);
  const [open, setOpen] = useState(() => trackingConfigured && getConsent() === null);
  useEffect(() => subscribe((s) => setPath(s.location.pathname)), [subscribe]);

  if (!open || !isOwnPage(path)) return null;
  const choose = (v: 'granted' | 'denied') => {
    setConsent(v);
    setOpen(false);
  };
  return (
    <div
      role="region"
      aria-label="Cookie choice"
      className="glass-nav sheen fixed inset-x-3 bottom-3 z-50 mb-safe flex flex-col gap-3 rounded-xl p-4 shadow-float sm:inset-x-auto sm:bottom-5 sm:left-5 sm:max-w-md"
    >
      <p className="text-ui text-mid">
        Can we use cookies from Meta and Google to see which of our ads bring sellers here? Nothing is shared from seller
        stores or buyer pages.{' '}
        {/* a plain link: the banner lives outside the router's context */}
        <a href="/privacy" className="text-hi underline underline-offset-2">
          Privacy policy
        </a>
      </p>
      <div className="flex gap-2">
        <Button size="sm" onClick={() => choose('granted')}>
          Allow
        </Button>
        <Button size="sm" variant="ghost" onClick={() => choose('denied')}>
          No thanks
        </Button>
      </div>
    </div>
  );
}
