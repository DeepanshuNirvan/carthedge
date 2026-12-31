import { useState } from 'react';
import { Link } from 'react-router-dom';
import { AlertTriangle, Search, UserX, Users } from 'lucide-react';
import type { ConsentSource, Customer } from '@/api/types';
import {
  useCustomer,
  useCustomerConsents,
  useCustomers,
  useEraseCustomer,
  useStopMarketing,
  useUpdateCustomer,
} from '@/api/customers';
import { useOrders } from '@/api/orders';
import { useAccess } from '@/api/team';
import { toast } from '@/store/ui';
import { formatDate, formatDateTime, timeAgo } from '@/lib/date';
import { PageHeader } from '../shell/PageHeader';
import { DownloadExcel } from '../exports/DownloadExcel';
import { Input, Select, Field } from '@/ui/Input';
import { Table, Td, Th, Tr } from '@/ui/Table';
import { MoneyText } from '@/ui/MoneyText';
import { Badge, StatusChip } from '@/ui/Badge';
import { Switch } from '@/ui/Switch';
import { Modal, Sheet } from '@/ui/Modal';
import { Button } from '@/ui/Button';
import { Avatar } from '@/ui/Avatar';
import { LoadMore } from '@/ui/LoadMore';
import { Skeleton, SkeletonRows } from '@/ui/Skeleton';
import { EmptyState } from '@/ui/EmptyState';

const consentSources: Record<ConsentSource, string> = {
  checkout: 'ticked the box at checkout',
  order_page: 'on their order page',
  whatsapp: 'replied on WhatsApp',
  unsubscribe_link: 'with the link in an offer',
  seller: 'stopped by your shop',
};

/**
 * WhatsApp offers: whether broadcasts reach this buyer, and the record behind
 * it — every yes and no, where it came from and the exact words agreed to.
 * A seller can stop offers on request but never turn them on.
 */
function OffersRecord({ customer }: { customer: Customer }) {
  const { data: consents } = useCustomerConsents(customer.id);
  const stop = useStopMarketing();
  return (
    <section>
      <div className="mb-1.5 flex items-center justify-between gap-3">
        <h3 className="text-[13px] font-semibold text-mid">Offers on WhatsApp</h3>
        <Badge tone={customer.marketingOptIn ? 'jade' : 'neutral'}>{customer.marketingOptIn ? 'Subscribed' : 'Not subscribed'}</Badge>
      </div>
      <p className="text-xs leading-relaxed text-low">
        {customer.marketingOptIn
          ? 'They said yes, so your broadcasts reach them.'
          : 'Broadcasts skip them until they say yes themselves: at checkout, on their order page or by replying START.'}
      </p>
      {consents && consents.length > 0 && (
        <ol className="mt-3 flex flex-col gap-3">
          {consents.map((c, i) => (
            <li key={i} className="flex gap-3">
              <span className="bulb mt-1.5 size-2 shrink-0" data-state={c.optIn ? 'done' : undefined} />
              <div className="min-w-0 text-sm">
                <p className="text-hi">
                  {c.optIn ? 'Said yes' : 'Stopped'}, {consentSources[c.source]}
                  {c.orderCode && <span className="font-mono text-xs text-low"> #{c.orderCode}</span>}
                </p>
                {c.wording && <p className="text-xs leading-relaxed text-mid">“{c.wording}”</p>}
                <p className="text-xs text-low">{formatDateTime(c.at)}</p>
              </div>
            </li>
          ))}
        </ol>
      )}
      {customer.marketingOptIn && (
        <Button
          variant="ghost"
          size="sm"
          className="mt-2"
          loading={stop.isPending}
          onClick={() =>
            stop.mutate(customer.id, {
              onSuccess: () => toast('success', 'Offers stopped', `${customer.name} won't get broadcasts.`),
              onError: (e) => toast('error', 'Could not stop offers', e.message),
            })
          }
        >
          Stop offers for this buyer
        </Button>
      )}
    </section>
  );
}

function CustomerDrawer({ customerId, onClose }: { customerId: string | null; onClose: () => void }) {
  const { data: customer } = useCustomer(customerId ?? undefined);
  const { admin, can } = useAccess();
  const seesOrders = can('orders', 'payments');
  const { data: orders } = useOrders({ customer: customer?.id, limit: 20 }, !!customer && seesOrders);
  const update = useUpdateCustomer();
  const erase = useEraseCustomer();
  const [confirmErase, setConfirmErase] = useState(false);
  const notSaved = (e: Error) => toast('error', 'Not saved', e.message);

  return (
    <Sheet open={!!customerId} onClose={onClose} title={customer?.name ?? 'Customer'}>
      {!customer ? (
        <SkeletonRows rows={5} />
      ) : (
        <div className="flex flex-col gap-6">
          <div className="flex items-center gap-4">
            <Avatar name={customer.name} className="size-12 text-base" />
            <div>
              <p className="font-mono text-sm text-mid">{customer.phone}</p>
              {customer.email && <p className="text-xs text-low">{customer.email}</p>}
              <p className="text-xs text-low">Buyer since {formatDate(customer.createdAt)}</p>
            </div>
            {customer.riskFlagged && (
              <Badge tone="danger" className="ml-auto">
                <AlertTriangle className="size-3" /> COD risk
              </Badge>
            )}
          </div>

          <div className="grid auto-cols-fr grid-flow-col divide-x rounded-xl bg-[rgb(var(--field)/0.04)] text-center hairline">
            <div className="p-3.5">
              <p className="text-xl font-semibold tracking-tight tnum text-hi">{customer.ordersCount}</p>
              <p className="text-xs text-low">orders</p>
            </div>
            {can('sales') && (
              <div className="p-3.5">
                <MoneyText paise={customer.totalSpent} compact className="text-xl font-semibold tracking-tight text-jade-ink" />
                <p className="text-xs text-low">spent</p>
              </div>
            )}
            <div className="p-3.5">
              <p className={`text-xl font-semibold tracking-tight tnum ${customer.codRefusals > 0 ? 'text-danger-ink' : 'text-hi'}`}>
                {customer.codRefusals}
              </p>
              <p className="text-xs text-low">COD refusals</p>
            </div>
            <div className="p-3.5">
              <p className="text-xl font-semibold tracking-tight tnum text-hi">{customer.returnsCount}</p>
              <p className="text-xs text-low">returns</p>
            </div>
          </div>

          <div className="grid gap-4 rounded-xl bg-[rgb(var(--field)/0.04)] p-4 hairline sm:grid-cols-2">
            <Field label="Segment">
              <Select
                value={customer.segment}
                onChange={(e) =>
                  update.mutate(
                    { id: customer.id, segment: e.target.value },
                    { onSuccess: () => toast('success', 'Segment updated'), onError: notSaved },
                  )
                }
              >
                <option value="retail">Retail</option>
                <option value="reseller">Reseller</option>
              </Select>
            </Field>
            <div className="flex items-end pb-2">
              <span className="flex items-center gap-2.5 text-sm text-hi">
                <Switch
                  checked={customer.riskFlagged}
                  label="Risk flag"
                  onChange={(riskFlagged) =>
                    update.mutate(
                      { id: customer.id, riskFlagged },
                      { onSuccess: () => toast('success', riskFlagged ? 'Flagged as risk' : 'Risk flag removed'), onError: notSaved },
                    )
                  }
                />
                Flag as COD risk
              </span>
            </div>
          </div>

          {customer.lastAddress.line && (
            <p className="rounded-xl bg-[rgb(var(--field)/0.04)] p-4 text-sm leading-relaxed text-mid hairline">
              {customer.lastAddress.line}, {customer.lastAddress.city}, {customer.lastAddress.state},{' '}
              {customer.lastAddress.pincode}
            </p>
          )}

          <OffersRecord customer={customer} />

          {seesOrders && (
          <section>
            <h3 className="mb-2 text-[13px] font-semibold text-mid">Order history</h3>
            {!orders ? (
              <SkeletonRows rows={2} />
            ) : orders.length > 0 ? (
              <ul className="divide-y">
                {orders.map((o) => (
                  <li key={o.id}>
                    <Link to={`/app/orders?order=${o.id}`} className="flex items-center gap-3 py-2.5 text-sm transition-colors hover:bg-field/5">
                      <span className="font-mono text-xs text-low">#{o.code}</span>
                      <StatusChip status={o.status} />
                      <span className="ml-auto text-xs text-low">{timeAgo(o.createdAt)}</span>
                      <MoneyText paise={o.total} className="w-20 text-right" />
                    </Link>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="text-sm text-low">No orders recorded.</p>
            )}
          </section>
          )}

          {admin && (
          <section className="border-t pt-4">
            <Button variant="dangerGhost" size="sm" icon={<UserX className="size-4" />} onClick={() => setConfirmErase(true)}>
              Erase this buyer's personal data
            </Button>
          </section>
          )}

          <Modal open={confirmErase} onClose={() => setConfirmErase(false)} title="Erase personal data">
            <p className="text-sm leading-relaxed text-mid">
              Use this when <span className="font-medium text-hi">{customer.name}</span> asks you to delete their data. Their name,
              phone, email, addresses and chats are removed for good. Orders stay in your records without their details, so your
              sales figures do not change. GST invoices you already issued keep the buyer's name, as tax law requires.
            </p>
            <div className="mt-5 flex gap-3">
              <Button
                variant="danger"
                loading={erase.isPending}
                onClick={() =>
                  erase.mutate(customer.id, {
                    onSuccess: () => {
                      toast('success', 'Personal data erased');
                      setConfirmErase(false);
                      onClose();
                    },
                    onError: (e) => toast('error', 'Could not erase', e.message),
                  })
                }
              >
                Erase for good
              </Button>
              <Button variant="ghost" onClick={() => setConfirmErase(false)}>
                Keep
              </Button>
            </div>
          </Modal>
        </div>
      )}
    </Sheet>
  );
}

export default function CustomersPage() {
  const [search, setSearch] = useState('');
  const [segment, setSegment] = useState('');
  const [riskOnly, setRiskOnly] = useState(false);
  const [openId, setOpenId] = useState<string | null>(null);
  const list = useCustomers({ search, segment, risk: riskOnly });
  const { data: customers, isLoading } = list;
  const filtering = !!search || !!segment || riskOnly;
  const seesSales = useAccess().can('sales');

  return (
    <>
      <PageHeader
        title="Customers"
        subtitle="Everyone who bought from you, and who may refuse COD"
        actions={
          <>
            <div className="relative basis-full sm:basis-auto">
              <Search className="pointer-events-none absolute left-3.5 top-1/2 size-4 -translate-y-1/2 text-low" />
              <Input
                placeholder="Name or phone…"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                className="h-11 rounded-full pl-10 sm:h-10 sm:w-52"
                aria-label="Search customers"
              />
            </div>
            <Select value={segment} onChange={(e) => setSegment(e.target.value)} className="h-11 rounded-full sm:h-10 sm:w-40" aria-label="Segment filter">
              <option value="">All segments</option>
              <option value="retail">Retail</option>
              <option value="reseller">Reseller</option>
            </Select>
            <span className="flex items-center justify-end gap-2 text-xs text-mid">
              <Switch checked={riskOnly} onChange={setRiskOnly} label="Risk only" />
              Risk only
            </span>
            <DownloadExcel
              start="customers"
              filters={{
                send: { customerSearch: search, segment, customerRisk: riskOnly ? 'true' : undefined },
                words: [search && `“${search}”`, segment === 'reseller' ? 'Reseller' : segment && 'Retail', riskOnly && 'Risk only'].filter(
                  (w): w is string => !!w,
                ),
              }}
            />
          </>
        }
      />

      {isLoading ? (
        <Skeleton className="h-72" />
      ) : customers && customers.length > 0 ? (
        <Table>
          <thead>
            <tr>
              <Th>Customer</Th>
              <Th className="hidden sm:table-cell">Segment</Th>
              <Th className="text-right">Orders</Th>
              {seesSales && <Th className="text-right">Spent</Th>}
              <Th className="hidden text-right sm:table-cell">Refusals</Th>
              <Th className="hidden sm:table-cell">Risk</Th>
              <Th className="hidden sm:table-cell">Last order</Th>
            </tr>
          </thead>
          <tbody>
            {customers.map((c: Customer) => (
              <Tr key={c.id} onClick={() => setOpenId(c.id)} className="cursor-pointer">
                {/* on a phone a long name breaks rather than push the money out */}
                <Td className="w-full max-w-0 sm:w-auto sm:max-w-none">
                  <p className="break-words font-medium text-hi">
                    {c.name}
                    {c.riskFlagged && <AlertTriangle className="ml-1.5 inline size-4 text-danger-ink sm:hidden" aria-label="Risk flagged" />}
                  </p>
                  <p className="font-mono text-xs text-low">{c.phone}</p>
                </Td>
                <Td className="hidden sm:table-cell">
                  <Badge tone={c.segment === 'reseller' ? 'gold' : 'neutral'} className="capitalize">{c.segment}</Badge>
                </Td>
                <Td className="text-right tnum">{c.ordersCount}</Td>
                {seesSales && (
                  <Td className="text-right">
                    <MoneyText paise={c.totalSpent} compact />
                  </Td>
                )}
                <Td className="hidden text-right tnum sm:table-cell">{c.codRefusals}</Td>
                <Td className="hidden sm:table-cell">{c.riskFlagged && <AlertTriangle className="size-4 text-danger-ink" aria-label="Risk flagged" />}</Td>
                <Td className="hidden text-xs text-low sm:table-cell">{c.lastOrderAt ? timeAgo(c.lastOrderAt) : '-'}</Td>
              </Tr>
            ))}
          </tbody>
        </Table>
      ) : (
        <EmptyState
          icon={<Users className="size-5" />}
          title={filtering ? 'No one matches' : 'No customers yet'}
          message={
            filtering
              ? 'Try another name, number or filter.'
              : 'Each order adds the buyer here, with what they spent, how often they come back and how they handle COD.'
          }
        />
      )}

      <LoadMore list={list} noun="customers" />
      <CustomerDrawer customerId={openId} onClose={() => setOpenId(null)} />
    </>
  );
}
