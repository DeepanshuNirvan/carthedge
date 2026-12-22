import { Button } from './Button';

/** The rest of a long list, asked for by hand. Renders nothing once it is all there. */
export function LoadMore({ list, noun }: { list: { data?: unknown[]; hasMore: boolean; loadingMore: boolean; loadMore: () => void }; noun: string }) {
  if (!list.hasMore) return null;
  return (
    <div className="mt-4 flex flex-col items-center gap-2">
      <Button variant="secondary" loading={list.loadingMore} onClick={list.loadMore}>
        Show more {noun}
      </Button>
      <p className="text-note text-low tnum">{(list.data?.length ?? 0).toLocaleString('en-IN')} shown</p>
    </div>
  );
}
