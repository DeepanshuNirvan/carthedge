import { useCallback, useSyncExternalStore } from 'react';
import { notifyManager, useQueryClient, type Query } from '@tanstack/react-query';
import { WifiOff } from 'lucide-react';
import { unanswered } from '@/api/http';
import { Button } from './Button';

/** On screen, asked for, never answered. */
const missing = (q: Query) =>
  q.isActive() && q.state.data === undefined && q.state.status === 'error' && unanswered(q.state.error);

/**
 * After a dropped connection a list looks exactly like a shop with nothing in
 * it. This strip says which one it is, for whatever its screen asked for, and
 * leaves by itself once the answers arrive.
 */
export function NotLoaded() {
  const qc = useQueryClient();
  const cache = qc.getQueryCache();
  const show = useSyncExternalStore(
    useCallback((changed) => cache.subscribe(notifyManager.batchCalls(changed)), [cache]),
    () => cache.getAll().some(missing),
  );
  if (!show) return null;
  return (
    <div
      role="alert"
      className="mb-5 flex flex-wrap items-center gap-x-4 gap-y-3 rounded-xl bg-gold-400/10 p-4 ring-1 ring-inset ring-gold-400/22"
    >
      <WifiOff className="size-5 shrink-0 text-gold-ink" aria-hidden />
      <p className="min-w-0 flex-1 basis-60 text-sm text-hi">
        This page did not load fully, so it can look empty. Check your internet connection and try again.
      </p>
      <Button variant="secondary" onClick={() => void qc.refetchQueries({ predicate: missing })}>
        Try again
      </Button>
    </div>
  );
}
