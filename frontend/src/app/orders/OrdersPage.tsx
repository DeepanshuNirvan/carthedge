import { useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { AlertTriangle, Check, ChevronLeft, ChevronRight, KanbanSquare, LayoutList, Search } from 'lucide-react';
import type { Order, OrderStatus } from '@/api/types';
import { orderStatuses } from '@/api/types';
import { useQueryClient } from '@tanstack/react-query';
import { useOrderBoard, useOrderList, useOrderMutations, useOrders } from '@/api/orders';
import { useReturns } from '@/api/aftersale';
import { useAccess } from '@/api/team';
import { PageHeader } from '../shell/PageHeader';
import { DownloadExcel } from '../exports/DownloadExcel';
import { OrderDrawer } from './OrderDrawer';
import { BulkBar, DroppedView, ReturnsView } from './OrdersExtras';
import { toast } from '@/store/ui';
import { cn } from '@/lib/cn';
import { timeAgo } from '@/lib/date';
import { Input, Select } from '@/ui/Input';
import { MoneyText } from '@/ui/MoneyText';
import { StatusChip } from '@/ui/Badge';
import { Table, Td, Th, Tr } from '@/ui/Table';
import { Tabs } from '@/ui/Tabs';
import { LoadMore } from '@/ui/LoadMore';
import { Skeleton } from '@/ui/Skeleton';
import { EmptyState } from '@/ui/EmptyState';
import { Modal } from '@/ui/Modal';
import { Button, IconButton } from '@/ui/Button';
import { BulbString } from '@/ui/BulbString';

const columnTitles: Record<OrderStatus, string> = {
  new: 'New',
  confirmed: 'Confirmed',
  packed: 'Packed',
  shipped: 'Shipped',
  delivered: 'Delivered',
  rto: 'RTO',
  cancelled: 'Cancelled',
};

/** Moves that cannot be taken back, and what each one does. */
const finalMoves: Partial<Record<OrderStatus, string>> = {
  cancelled: 'The buyer is told and the stock comes back.',
  rto: 'The stock comes back, and a refused COD parcel counts against this buyer.',
};

/** An open COD parcel that may bounce: the same rule the dashboard counts by. */
const atRisk = (o: Order) =>
  o.paymentMethod === 'cod' &&
  ['new', 'confirmed', 'packed', 'shipped'].includes(o.status) &&
  (o.riskFlagged || (!o.codConfirmedAt && o.paymentStatus !== 'token_paid'));

function OrderCard({ order, onOpen }: { order: Order; onOpen: () => void }) {
  const { can } = useAccess();
  return (
    <button
      draggable={can('orders')}
      onDragStart={(e) => {
        e.dataTransfer.setData('text/order-id', order.id);
        e.dataTransfer.effectAllowed = 'move';
      }}
      onClick={onOpen}
      className={cn(
        'panel w-full rounded-md p-3.5 text-left transition-[transform,box-shadow] duration-micro ease-enter hover:-translate-y-0.5 hover:shadow-raised active:scale-[0.99]',
        can('orders') && 'cursor-grab active:cursor-grabbing',
      )}
    >
      <div className="flex items-center justify-between gap-2">
        <p className="truncate text-sm font-medium text-hi">{order.customerName}</p>
        <MoneyText paise={order.total} className="shrink-0 text-sm" />
      </div>
      <p className="mt-0.5 truncate text-xs text-low">
        {order.items.map((i) => `${i.qty}× ${i.name}`).join(', ')}
      </p>
      <div className="mt-2.5 flex flex-wrap items-center gap-1.5">
        <span
          className={cn(
            'inline-flex items-center gap-0.5 rounded-full px-2 py-0.5 text-[10.5px] font-semibold',
            order.paymentMethod === 'cod' ? 'bg-gold-400/14 text-gold-ink' : 'bg-jade-500/12 text-jade-ink',
          )}
        >
          {order.paymentMethod === 'cod' ? 'COD' : 'Prepaid'}
          {order.paymentMethod === 'cod' && order.codConfirmedAt && <Check className="size-3" strokeWidth={3} aria-label="confirmed" />}
        </span>
        {order.riskFlagged && (
          <span className="inline-flex items-center gap-0.5 rounded-full bg-danger/12 px-2 py-0.5 text-[10px] font-semibold text-danger-ink">
            <AlertTriangle className="size-3" /> Risk
          </span>
        )}
        {order.courierTrackingId && (
          <span className="truncate font-mono text-[10px] text-low">{order.courierName}</span>
        )}
        <span className="ml-auto text-[10px] text-low">{timeAgo(order.createdAt)}</span>
      </div>
    </button>
  );
}

/** Unlit bulbs: an empty lane is waiting, not broken. */
function EmptyLane() {
  return (
    <div className="flex flex-1 flex-col items-center justify-center gap-2.5 py-8" aria-label="No orders here">
      <BulbString count={5} />
      <span className="text-xs text-dim">Nothing here</span>
    </div>
  );
}

/**
 * The board endpoint carries the last 60 days, while its counts are all-time.
 * When a lane has a count but no cards, load its most recent orders from the
 * list endpoint so the seller still sees real cards instead of an empty lane.
 */
function LaneFallback({
  status,
  filter,
  onOpen,
}: {
  status: OrderStatus;
  filter: (o: Order) => boolean;
  onOpen: (id: string) => void;
}) {
  const { data, isLoading } = useOrders({ status, limit: 12 });
  if (isLoading) return <Skeleton className="h-24 rounded-md" />;
  const orders = (data ?? []).filter(filter);
  if (orders.length === 0) return <EmptyLane />;
  return (
    <>
      {orders.map((o) => (
        <OrderCard key={o.id} order={o} onOpen={() => onOpen(o.id)} />
      ))}
      <p className="px-1 pt-1 text-center text-xs text-low">Older than 60 days</p>
    </>
  );
}

export default function OrdersPage() {
  // ?order= opens a card directly: alerts and notifications link here.
  // ?show=risk lists the parcels behind the dashboard's "COD at risk"
  const [params, setParams] = useSearchParams();
  const showRisk = params.get('show') === 'risk';
  const [view, setView] = useState<'board' | 'table' | 'returns' | 'dropped'>(showRisk ? 'table' : 'board');
  const [search, setSearch] = useState('');
  const [payment, setPayment] = useState(showRisk ? 'risk' : '');
  const [statusFilter, setStatusFilter] = useState('');
  const openOrderId = params.get('order');
  const setOpenOrderId = (id: string | null) => {
    if (id) params.set('order', id);
    else params.delete('order');
    setParams(params, { replace: !id });
  };
  const [selected, setSelected] = useState<string[]>([]);
  const { data: openReturns } = useReturns('open');
  const [pendingMove, setPendingMove] = useState<{ id: string; status: OrderStatus; name: string } | null>(null);
  const [dropTarget, setDropTarget] = useState<OrderStatus | null>(null);

  const { data: board, isLoading } = useOrderBoard();
  const list = useOrderList(
    { search, status: statusFilter, ...(payment === 'risk' ? { risk: true } : { payment }) },
    view === 'table',
  );
  const { data: tableOrders, isLoading: tableLoading } = list;
  const { setStatus } = useOrderMutations();
  const mayPack = useAccess().can('orders');
  const qc = useQueryClient();
  const boardRef = useRef<HTMLDivElement>(null);
  const [edges, setEdges] = useState({ left: false, right: false });
  const measureEdges = () => {
    const el = boardRef.current;
    if (!el) return;
    setEdges({ left: el.scrollLeft > 4, right: el.scrollLeft + el.clientWidth < el.scrollWidth - 4 });
  };
  useEffect(measureEdges, [board, view]);
  useEffect(() => {
    window.addEventListener('resize', measureEdges);
    return () => window.removeEventListener('resize', measureEdges);
  }, []);
  const scrollBoard = (dir: 1 | -1) => boardRef.current?.scrollBy({ left: dir * 280, behavior: 'smooth' });

  // a card may come from the board or from a lane's fallback list; find it in either
  const findOrder = (id: string): Order | undefined =>
    Object.values(board?.columns ?? {})
      .flat()
      .find((o) => o.id === id) ??
    qc
      .getQueriesData<unknown>({ queryKey: ['orders'] })
      .flatMap(([, d]) => (d && typeof d === 'object' && 'orders' in d ? (d as { orders: Order[] }).orders : []))
      .find((o) => o.id === id);

  const filterCard = (o: Order) => {
    if (payment === 'risk' ? !atRisk(o) : payment && o.paymentMethod !== payment) return false;
    if (!search) return true;
    const q = search.toLowerCase();
    return (
      o.customerName.toLowerCase().includes(q) ||
      o.code.toLowerCase().includes(q) ||
      o.customerPhone.includes(q)
    );
  };

  const columns = useMemo(
    () =>
      orderStatuses.map((st) => ({
        status: st,
        orders: (board?.columns[st] ?? []).filter(filterCard),
      })),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [board, search, payment],
  );

  const move = (id: string, status: OrderStatus) => {
    setStatus.mutate(
      { id, status },
      {
        onError: (e) => toast('error', 'Could not move order', e.message),
      },
    );
  };

  const onDrop = (status: OrderStatus, e: React.DragEvent) => {
    e.preventDefault();
    setDropTarget(null);
    const id = e.dataTransfer.getData('text/order-id');
    if (!id) return;
    const order = findOrder(id);
    if (!order || order.status === status) return;
    if (finalMoves[status]) {
      setPendingMove({ id, status, name: order.customerName });
    } else {
      move(id, status);
    }
  };

  // the download follows what the board or list shows; the returns tab filters nothing
  const byStatus = view === 'table' ? (statusFilter as OrderStatus | '') : '';
  const listed = view === 'board' || view === 'table';
  const downloadFilters = {
    send: listed ? { search, status: byStatus, ...(payment === 'risk' ? { risk: 'true' } : { payment }) } : {},
    words: listed
      ? [
          search && `“${search}”`,
          byStatus && columnTitles[byStatus],
          { cod: 'COD', prepaid: 'Prepaid', risk: 'COD at risk' }[payment],
        ].filter((w): w is string => !!w)
      : [],
  };

  return (
    <>
      <PageHeader
        title="Orders"
        subtitle={
          view === 'board' ? (
            <>
              <span className="lg:hidden">{mayPack ? 'Tap a card to open it and move it along' : 'Tap a card to open it'}</span>
              <span className="hidden lg:inline">{mayPack ? 'Click a card to open it, or drag it to another column' : 'Click a card to open it'}</span>
            </>
          ) : view === 'table' ? (
            mayPack ? 'Tick orders to move, print or cancel them together' : 'Every order, newest first'
          ) : view === 'returns' ? (
            'Return and exchange requests from buyers and from you'
          ) : (
            'Buyers who verified their number but did not place the order'
          )
        }
        actions={
          <>
            {(view === 'board' || view === 'table') && (
              <>
                <div className="relative basis-full sm:basis-auto">
                  <Search className="pointer-events-none absolute left-3.5 top-1/2 size-4 -translate-y-1/2 text-low" />
                  <Input
                    placeholder="Search buyer, code, phone…"
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                    className="h-11 rounded-full pl-10 sm:h-10 sm:w-64"
                    aria-label="Search orders"
                  />
                </div>
                <Select value={payment} onChange={(e) => setPayment(e.target.value)} className="h-11 rounded-full sm:h-10 sm:w-40" aria-label="Payment filter">
                  <option value="">All payments</option>
                  <option value="cod">COD</option>
                  <option value="prepaid">Prepaid</option>
                  <option value="risk">COD at risk</option>
                </Select>
              </>
            )}
            {view === 'dropped' ? <DownloadExcel key="leads" start="leads" /> : <DownloadExcel key="orders" start="orders" filters={downloadFilters} />}
            <Tabs
              tabs={[
                { value: 'board', label: 'Board' },
                { value: 'table', label: 'List' },
                { value: 'returns', label: 'Returns', count: openReturns?.length || undefined },
                { value: 'dropped', label: 'Dropped' },
              ]}
              value={view}
              onChange={(v) => {
                setView(v);
                setSelected([]);
              }}
              className="max-w-full overflow-x-auto"
            />
          </>
        }
      />

      {view === 'returns' ? (
        <ReturnsView onOpen={setOpenOrderId} />
      ) : view === 'dropped' ? (
        <DroppedView />
      ) : view === 'board' ? (
        <>
        {/* the board holds the last 60 days; an older order is only in the list */}
        {search && (
          <button type="button" onClick={() => setView('table')} className="mb-2 min-h-9 text-sm font-medium text-jade-ink hover:underline">
            Search every order in the list
          </button>
        )}
        {/* the board is wider than the screen: say so where the eye already is, not in a scrollbar below the fold */}
        <div className="mb-2 hidden items-center justify-end gap-1 sm:flex">
          <span className="mr-2 text-xs text-low">{orderStatuses.length} lanes</span>
          <IconButton label="Scroll lanes left" disabled={!edges.left} onClick={() => scrollBoard(-1)} className="neu disabled:opacity-35">
            <ChevronLeft className="size-4" />
          </IconButton>
          <IconButton label="Scroll lanes right" disabled={!edges.right} onClick={() => scrollBoard(1)} className="neu disabled:opacity-35">
            <ChevronRight className="size-4" />
          </IconButton>
        </div>
        <div
          ref={boardRef}
          onScroll={measureEdges}
          className={cn(
            'rail -mx-4 flex snap-x snap-mandatory scroll-px-4 gap-3 px-4 pb-4 sm:mx-0 sm:snap-none sm:px-0 sm:[scrollbar-width:thin]',
            edges.right && 'sm:[mask-image:linear-gradient(90deg,black_calc(100%-4rem),transparent)]',
          )}
        >
          {columns.map((col) => (
            <section
              key={col.status}
              aria-label={columnTitles[col.status]}
              onDragOver={(e) => {
                e.preventDefault();
                setDropTarget(col.status);
              }}
              onDragLeave={() => setDropTarget((t) => (t === col.status ? null : t))}
              onDrop={(e) => onDrop(col.status, e)}
              className={cn(
                'flex w-[82vw] max-w-72 shrink-0 snap-start flex-col rounded-lg bg-[rgb(var(--field)/0.035)] shadow-[inset_0_0_0_1px_rgb(var(--line)/var(--line-a))] transition-shadow duration-micro sm:w-64',
                dropTarget === col.status && 'shadow-[inset_0_0_0_2px_rgb(var(--jade-500))]',
              )}
            >
              <header className="flex items-center justify-between px-3.5 py-3">
                <h2 className="flex items-center gap-2 text-[13px] font-semibold text-hi">
                  <span className="bulb size-2" data-lit={col.orders.length > 0} />
                  {columnTitles[col.status]}
                  <span className="rounded-full bg-[rgb(var(--field)/0.08)] px-1.5 text-[11px] font-medium text-low tnum">
                    {board?.counts[col.status] ?? 0}
                  </span>
                </h2>
              </header>
              <div className="flex min-h-32 flex-col gap-2.5 px-2.5 pb-3">
                {isLoading ? (
                  <>
                    <Skeleton className="h-24" />
                    <Skeleton className="h-24" />
                  </>
                ) : col.orders.length > 0 ? (
                  <>
                    {col.orders.map((o) => (
                      <OrderCard key={o.id} order={o} onOpen={() => setOpenOrderId(o.id)} />
                    ))}
                    {/* a lane carries its newest cards; say so rather than end as if that were all */}
                    {(board?.columns[col.status].length ?? 0) < (board?.counts[col.status] ?? 0) && (
                      <button
                        type="button"
                        onClick={() => {
                          setStatusFilter(col.status);
                          setView('table');
                        }}
                        className="min-h-11 rounded-md px-1 text-center text-xs font-medium text-jade-ink hover:underline"
                      >
                        See all {(board?.counts[col.status] ?? 0).toLocaleString('en-IN')} in the list
                      </button>
                    )}
                  </>
                ) : (board?.counts[col.status] ?? 0) > 0 ? (
                  <LaneFallback status={col.status} filter={filterCard} onOpen={setOpenOrderId} />
                ) : (
                  <EmptyLane />
                )}
              </div>
            </section>
          ))}
        </div>
        </>
      ) : (
        <>
          <div className="mb-3 sm:w-40">
            <Select
              value={statusFilter}
              onChange={(e) => setStatusFilter(e.target.value)}
              className="h-11 sm:h-10"
              aria-label="Status filter"
            >
              <option value="">All statuses</option>
              {orderStatuses.map((s) => (
                <option key={s} value={s}>
                  {columnTitles[s]}
                </option>
              ))}
            </Select>
          </div>
          {tableLoading ? (
            <Skeleton className="h-64" />
          ) : tableOrders && tableOrders.length > 0 ? (
            <Table>
              <thead>
                <tr>
                  {mayPack && (
                  <Th className="w-10">
                    <input
                      type="checkbox"
                      aria-label="Select the orders shown, up to 100"
                      className="size-4 accent-jade-500"
                      checked={selected.length > 0 && selected.length === Math.min(tableOrders.length, 100)}
                      onChange={(e) => setSelected(e.target.checked ? tableOrders.slice(0, 100).map((o) => o.id) : [])}
                    />
                  </Th>
                  )}
                  <Th className="hidden sm:table-cell">Order</Th>
                  <Th>Buyer</Th>
                  <Th className="hidden sm:table-cell">Items</Th>
                  <Th className="hidden sm:table-cell">Payment</Th>
                  <Th>Status</Th>
                  <Th className="text-right">Total</Th>
                </tr>
              </thead>
              <tbody>
                {tableOrders.map((o) => (
                  <Tr key={o.id} onClick={() => setOpenOrderId(o.id)} className="cursor-pointer">
                    {mayPack && (
                    <Td onClick={(e) => e.stopPropagation()} className="w-10 pr-0 sm:pr-4">
                      <input
                        type="checkbox"
                        aria-label={`Select order ${o.code}`}
                        className="size-4 accent-jade-500"
                        checked={selected.includes(o.id)}
                        onChange={(e) => setSelected((s) => (e.target.checked ? [...s, o.id] : s.filter((x) => x !== o.id)))}
                      />
                    </Td>
                    )}
                    <Td className="hidden font-mono text-xs sm:table-cell">{o.code}</Td>
                    <Td>
                      <p className="break-words font-medium text-hi">{o.customerName}</p>
                      <p className="font-mono text-xs text-low">
                        <span className="sm:hidden">{o.code}</span>
                        <span className="hidden sm:inline">{o.customerPhone}</span>
                      </p>
                    </Td>
                    <Td className="hidden max-w-52 truncate text-mid sm:table-cell">
                      {o.items.map((i) => `${i.qty}× ${i.name}`).join(', ')}
                    </Td>
                    <Td className="hidden text-xs text-mid sm:table-cell">{o.paymentMethod === 'cod' ? 'COD' : 'Prepaid'}</Td>
                    <Td>
                      <StatusChip status={o.status} />
                    </Td>
                    <Td className="text-right">
                      <MoneyText paise={o.total} />
                    </Td>
                  </Tr>
                ))}
              </tbody>
            </Table>
          ) : (
            <EmptyState
              icon={view === 'table' ? <LayoutList className="size-5" /> : <KanbanSquare className="size-5" />}
              title="No orders match"
              message="Try clearing the filters, or share a checkout link to get orders flowing."
            />
          )}
          <LoadMore list={list} noun="orders" />
        </>
      )}

      {mayPack && view === 'table' && selected.length > 0 && <BulkBar ids={selected} onClear={() => setSelected([])} />}

      <OrderDrawer orderId={openOrderId} onClose={() => setOpenOrderId(null)} />

      <Modal open={!!pendingMove} onClose={() => setPendingMove(null)} title="Confirm move">
        <p className="text-sm text-mid">
          Move <span className="font-medium text-hi">{pendingMove?.name}</span>&apos;s order to{' '}
          <span className="font-medium text-danger-ink">{pendingMove && columnTitles[pendingMove.status]}</span>?{' '}
          {pendingMove && finalMoves[pendingMove.status]} It cannot be moved back.
        </p>
        <div className="mt-5 flex gap-3">
          <Button
            variant="danger"
            onClick={() => {
              if (pendingMove) move(pendingMove.id, pendingMove.status);
              setPendingMove(null);
            }}
          >
            Yes, move it
          </Button>
          <Button variant="ghost" onClick={() => setPendingMove(null)}>
            Keep as is
          </Button>
        </div>
      </Modal>
    </>
  );
}
