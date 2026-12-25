import { keepPreviousData, useInfiniteQuery } from '@tanstack/react-query';
import type { QueryKey } from '@tanstack/react-query';

export const PAGE_SIZE = 50;

/**
 * A list the server hands out a page at a time. A full page means there may be
 * another, so the screen offers it (ui/LoadMore) instead of silently ending.
 */
export function usePaged<T extends { id: string }>(
  queryKey: QueryKey,
  fetchPage: (page: number) => Promise<T[]>,
  enabled = true,
  /** how often to look again, given the rows on screen; false = not at all */
  refetchEvery?: (rows: T[]) => number | false,
  /** rows asked for per page; fetchPage must ask for as many */
  size = PAGE_SIZE,
) {
  const q = useInfiniteQuery({
    queryKey,
    initialPageParam: 1,
    queryFn: ({ pageParam }) => fetchPage(pageParam),
    getNextPageParam: (last, _all, page) => (last.length === size ? page + 1 : undefined),
    // typing in a search box keeps the old rows until the new ones arrive
    placeholderData: keepPreviousData,
    enabled,
    refetchInterval: (query) => refetchEvery?.(query.state.data?.pages.flat() ?? []) ?? false,
  });
  return {
    // a row added while paging shifts the next page by one: keep each id once
    data: q.data && [...new Map(q.data.pages.flat().map((row) => [row.id, row])).values()],
    isLoading: q.isLoading,
    hasMore: q.hasNextPage,
    loadingMore: q.isFetchingNextPage,
    moreFailed: q.isFetchNextPageError,
    loadMore: () => void q.fetchNextPage(),
  };
}
