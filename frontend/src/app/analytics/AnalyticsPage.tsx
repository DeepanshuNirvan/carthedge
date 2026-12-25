import { useState } from 'react';
import { download } from '@/api/http';
import { toast } from '@/store/ui';
import { EmptyState } from '@/ui/EmptyState';
import { useMonthlyReport, useSales, useTopProducts } from '@/api/analytics';
import { PageHeader } from '../shell/PageHeader';
import { SalesAreaChart, OrdersBarChart, TopProductsChart } from './charts';
import { Card, CardHeader } from '@/ui/Card';
import { Tabs } from '@/ui/Tabs';
import { MoneyText } from '@/ui/MoneyText';
import { StatusChip } from '@/ui/Badge';
import { Skeleton } from '@/ui/Skeleton';
import { Button } from '@/ui/Button';

const ranges = [
  { value: '7', label: '7 days' },
  { value: '30', label: '30 days' },
  { value: '90', label: '90 days' },
] as const;

/** The month it is now for the seller, as the picker writes it. */
const thisMonth = new Date().toLocaleDateString('en-CA', { year: 'numeric', month: '2-digit', timeZone: 'Asia/Kolkata' }).slice(0, 7);

export default function AnalyticsPage() {
  const [range, setRange] = useState<'7' | '30' | '90'>('30');
  const [month, setMonth] = useState('');
  const { data: sales } = useSales(Number(range));
  const { data: top } = useTopProducts(Number(range));
  const { data: report } = useMonthlyReport(/^\d{4}-\d{2}$/.test(month) ? month : undefined);

  const [exporting, setExporting] = useState(false);
  // every order of the month as a spreadsheet, amounts in rupees
  const exportReport = async () => {
    if (!report) return;
    setExporting(true);
    try {
      await download('/api/v1/reports/monthly', { month: report.month, format: 'csv' }, `carthedge-${report.month}.csv`);
    } catch (e) {
      toast('error', 'Could not export', e instanceof Error ? e.message : undefined);
    } finally {
      setExporting(false);
    }
  };

  return (
    <>
      <PageHeader
        title="Analytics"
        actions={<Tabs tabs={[...ranges]} value={range} onChange={setRange} />}
      />

      <div className="grid gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader title="Revenue" subtitle={`Last ${range} days`} />
          <div className="p-3 pt-4">{sales ? <SalesAreaChart series={sales} /> : <Skeleton className="m-2 h-60" />}</div>
        </Card>
        <Card>
          <CardHeader title="Orders" subtitle={`Last ${range} days`} />
          <div className="p-3 pt-4">{sales ? <OrdersBarChart series={sales} /> : <Skeleton className="m-2 h-60" />}</div>
        </Card>
      </div>

      <div className="mt-4 grid items-start gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader title="Top products" subtitle={`By revenue, last ${range} days`} />
          <div className="p-3 pt-4">
            {!top ? (
              <Skeleton className="m-2 h-60" />
            ) : top.length > 0 ? (
              <TopProductsChart products={top} />
            ) : (
              <EmptyState title="No sales in this period" message="Your best sellers rank here once orders come in." />
            )}
          </div>
        </Card>

        <Card>
          <CardHeader
            title="Monthly report"
            subtitle="Accountant-ready summary"
            action={
              <div className="flex flex-wrap items-center gap-2">
                <input
                  type="month"
                  max={thisMonth}
                  aria-label="Report month"
                  value={month || report?.month || ''}
                  onChange={(e) => setMonth(e.target.value)}
                  className="h-11 w-44 rounded-full neu-inset px-3.5 text-base sm:h-10 sm:text-sm text-hi focus:shadow-[inset_0_0_0_1.5px_rgb(var(--jade-400))] focus:outline-none"
                />
                <Button variant="secondary" size="sm" onClick={exportReport} loading={exporting} disabled={!report}>
                  Export CSV
                </Button>
              </div>
            }
          />
          <div className="p-5 pt-4">
            {report ? (
              <dl className="grid grid-cols-2 gap-4 sm:grid-cols-3">
                <div>
                  <dt className="text-xs text-low">Orders</dt>
                  <dd className="mt-0.5 text-xl font-semibold tracking-tight tnum text-hi">{report.orders}</dd>
                </div>
                <div>
                  <dt className="text-xs text-low">Revenue</dt>
                  <dd className="mt-0.5 text-xl font-semibold tracking-tight text-hi">
                    <MoneyText paise={report.revenue} compact />
                  </dd>
                </div>
                <div>
                  <dt className="text-xs text-low">RTO saved</dt>
                  <dd className="mt-0.5 text-xl font-semibold tracking-tight text-jade-ink">
                    <MoneyText paise={report.rtoMeter?.savedThisMonth ?? 0} compact />
                  </dd>
                </div>
                <div>
                  <dt className="text-xs text-low">COD revenue</dt>
                  <dd className="mt-0.5 text-[15px] font-semibold text-hi tnum">
                    <MoneyText paise={report.codRevenue} compact />
                  </dd>
                </div>
                <div>
                  <dt className="text-xs text-low">Prepaid revenue</dt>
                  <dd className="mt-0.5 text-[15px] font-semibold text-hi tnum">
                    <MoneyText paise={report.prepaidRevenue} compact />
                  </dd>
                </div>
                <div>
                  <dt className="text-xs text-low">Refunded</dt>
                  <dd className="mt-0.5 text-title font-semibold text-hi tnum">
                    <MoneyText paise={report.refunded} compact />
                  </dd>
                </div>
                <div className="col-span-2 sm:col-span-3">
                  <dt className="mb-2 text-xs text-low">Orders by status</dt>
                  <dd className="flex flex-wrap gap-2">
                    {Object.entries(report.ordersByStatus ?? {}).map(([status, count]) => (
                      <span key={status} className="flex items-center gap-1.5">
                        <StatusChip status={status} />
                        <span className="text-xs font-semibold text-mid tnum">{count}</span>
                      </span>
                    ))}
                  </dd>
                </div>
              </dl>
            ) : (
              <Skeleton className="h-40" />
            )}
          </div>
        </Card>
      </div>
    </>
  );
}
