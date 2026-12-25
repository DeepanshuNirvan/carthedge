import { useState } from 'react';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import { motion } from 'framer-motion';
import { PackageCheck, PackageSearch, ShieldAlert } from 'lucide-react';
import { confirmCod, useCodSummary } from '@/api/storefront';
import { Seo } from '@/lib/seo';
import { Wordmark } from '@/marketing/Wordmark';
import { ThemeToggle } from '@/ui/ThemeToggle';
import { Button } from '@/ui/Button';
import { MoneyText } from '@/ui/MoneyText';
import { Skeleton } from '@/ui/Skeleton';
import { SuccessMark } from '@/ui/SuccessMark';
import { buttonLink } from '@/ui/buttonLink';
import { LaneGround } from '@/ui/LaneGround';
import { toast } from '@/store/ui';
import { BuyerNotice } from '../BuyerNotice';

/** The RTO-cutting screen: buyer confirms they will accept the COD delivery. */
export default function CodConfirmPage() {
  const { orderCode = '' } = useParams();
  const [params] = useSearchParams();
  const token = params.get('token') ?? '';
  const summary = useCodSummary(orderCode, token);
  const { data } = summary;
  const [justConfirmed, setConfirmed] = useState(false);
  const confirmed = justConfirmed || data?.confirmed;
  const [busy, setBusy] = useState(false);

  const confirm = async () => {
    setBusy(true);
    try {
      await confirmCod(orderCode, token);
      setConfirmed(true);
    } catch (e) {
      toast('error', 'Could not confirm', e instanceof Error ? e.message : 'This link may have expired.');
    } finally {
      setBusy(false);
    }
  };

  const closed = data && !confirmed && !['new', 'confirmed', 'packed'].includes(data.status);
  if (!token || (summary.isError && !data) || closed) {
    return (
      <BuyerNotice
        failed={summary}
        icon={<ShieldAlert className="size-5" />}
        title={closed ? 'Nothing left to confirm' : token ? 'This link has expired' : 'Confirmation link incomplete'}
        message={
          closed
            ? `This order was already ${data.status === 'rto' ? 'returned to the seller' : data.status}.`
            : token
              ? 'Ask the seller to send you a fresh one. You can still track this order.'
              : 'Open the exact link the seller sent you on WhatsApp. You can still track this order.'
        }
        actions={
          orderCode && (
            <Link to={`/o/${orderCode}`} className={buttonLink('secondary')}>
              <PackageSearch className="size-4" aria-hidden /> Track order {orderCode}
            </Link>
          )
        }
      />
    );
  }

  return (
    <div className="min-h-dvh">
      <Seo title="Confirm your order | CartHedge" description="Confirm your cash-on-delivery order." noIndex />
      <LaneGround />
      <header className="glass-bar sticky top-0 z-30 shadow-[0_1px_0_rgb(var(--line)/var(--line-a))]">
        <div className="mx-auto flex w-full max-w-lg items-center justify-between px-4 pb-2.5 pt-[calc(0.6rem+env(safe-area-inset-top))]">
          <Wordmark />
          <ThemeToggle />
        </div>
      </header>

      <main className="mx-auto w-full max-w-lg px-4 pb-[calc(2.5rem+env(safe-area-inset-bottom))] pt-10">
        <motion.div
          initial={{ opacity: 0, y: 16 }}
          animate={{ opacity: 1, y: 0 }}
          transition={{ duration: 0.44, ease: [0.16, 1, 0.3, 1] }}
          className="panel rounded-xl p-6 text-center sm:p-8"
        >
          {confirmed ? (
            <>
              <SuccessMark />
              <h1 className="mt-5 text-d4 font-semibold text-hi">Order confirmed</h1>
              <p className="mt-2 text-sm leading-relaxed text-mid">
                Thanks! Your order <span className="font-mono text-hi">{orderCode}</span> is being packed. Keep{' '}
                {data ? <MoneyText paise={data.due} className="font-semibold text-hi" /> : 'the cash'} ready at delivery.
              </p>
              <Link to={`/o/${orderCode}`} className={`${buttonLink('secondary')} mt-6`}>
                Track your order
              </Link>
            </>
          ) : (
            <>
              <span className="mx-auto flex size-18 items-center justify-center rounded-full bg-gold-400/14">
                <PackageCheck className="size-8 text-gold-ink" />
              </span>
              <h1 className="mt-5 text-d4 font-semibold text-hi">Confirm your COD order</h1>
              <p className="mt-2 text-sm leading-relaxed text-mid">
                Check it is right, then confirm that you will accept the delivery and pay at your door.
              </p>
              {data ? (
                <dl className="mt-6 flex flex-col gap-3 rounded-lg bg-field/5 p-4 text-left text-sm hairline">
                  <div>
                    <dt className="text-xs text-low">
                      {data.businessName}, order <span className="font-mono">{orderCode}</span>
                    </dt>
                    {data.items.map((it, i) => (
                      <dd key={i} className="mt-0.5 text-hi">
                        {it.qty} × {it.name}
                        {it.variant && ` (${it.variant})`}
                      </dd>
                    ))}
                  </div>
                  <div>
                    <dt className="text-xs text-low">Pay at delivery</dt>
                    <dd className="mt-0.5">
                      <MoneyText paise={data.due} className="font-semibold text-hi" />
                    </dd>
                  </div>
                  <div>
                    <dt className="text-xs text-low">Deliver to</dt>
                    <dd className="mt-0.5 break-words text-hi">
                      {[data.address.line, data.address.city, data.address.state, data.address.pincode].filter(Boolean).join(', ')}
                    </dd>
                  </div>
                </dl>
              ) : (
                <Skeleton className="mt-6 h-44 w-full rounded-lg" />
              )}
              <Button size="lg" className="mt-6 w-full" loading={busy} disabled={!data} onClick={confirm}>
                Yes, I&apos;ll accept the delivery
              </Button>
              <p className="mt-4 text-xs leading-relaxed text-low">
                Wrong address, or changed your mind?{' '}
                <Link to={`/o/${orderCode}`} className="underline underline-offset-2 hover:text-mid">
                  Open your order
                </Link>{' '}
                to change the address or cancel it.
              </p>
            </>
          )}
        </motion.div>
      </main>
    </div>
  );
}
