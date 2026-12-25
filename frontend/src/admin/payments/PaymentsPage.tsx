import { Receipt } from 'lucide-react';
import { useAdminPayments } from '@/api/admin';
import { PageHeader } from '@/app/shell/PageHeader';
import { Table, Td, Th, Tr } from '@/ui/Table';
import { MoneyText } from '@/ui/MoneyText';
import { StatusChip } from '@/ui/Badge';
import { Skeleton } from '@/ui/Skeleton';
import { EmptyState } from '@/ui/EmptyState';
import { LoadMore } from '@/ui/LoadMore';
import { formatDateTime } from '@/lib/date';

export default function PaymentsPage() {
  const list = useAdminPayments();
  const { data: payments, isLoading } = list;

  return (
    <>
      <PageHeader title="Payments" subtitle="Plans and top-ups sellers paid CartHedge for" />
      {isLoading ? (
        <Skeleton className="h-72" />
      ) : payments && payments.length > 0 ? (
        <>
          <Table>
            <thead>
              <tr>
                <Th>Business</Th>
                <Th className="hidden sm:table-cell">Paid for</Th>
                <Th className="text-right">Amount</Th>
                <Th>Status</Th>
                <Th className="hidden md:table-cell">Invoice</Th>
                <Th className="hidden sm:table-cell">When</Th>
              </tr>
            </thead>
            <tbody>
              {payments.map((p) => (
                <Tr key={p.id}>
                  <Td>
                    <p className="font-medium text-hi">{p.businessName}</p>
                    <p className="font-mono text-xs text-low">/{p.businessCode}</p>
                    {/* the columns a phone has no room for */}
                    <p className="mt-0.5 text-xs text-mid sm:hidden">
                      {p.paidFor || '-'}, {formatDateTime(p.createdAt)}
                    </p>
                  </Td>
                  <Td className="hidden text-xs font-medium text-mid sm:table-cell">{p.paidFor || '-'}</Td>
                  <Td className="text-right">
                    <MoneyText paise={p.amount} />
                  </Td>
                  <Td>
                    <StatusChip status={p.status} />
                  </Td>
                  <Td className="hidden text-xs md:table-cell">
                    <p className="font-mono text-mid">{p.invoiceNumber || '-'}</p>
                    <p className="font-mono text-low">{p.autopay ? 'Autopay' : p.razorpayOrderId}</p>
                  </Td>
                  <Td className="hidden whitespace-nowrap text-xs text-low sm:table-cell">{formatDateTime(p.createdAt)}</Td>
                </Tr>
              ))}
            </tbody>
          </Table>
          <LoadMore list={list} noun="payments" />
        </>
      ) : (
        <EmptyState icon={<Receipt className="size-5" />} title="No payments yet" />
      )}
    </>
  );
}
