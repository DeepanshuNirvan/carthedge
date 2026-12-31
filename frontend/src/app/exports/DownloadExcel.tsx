import { useState } from 'react';
import { Download } from 'lucide-react';
import { downloadSheets, type ExportSheet } from '@/api/exports';
import { useAccess } from '@/api/team';
import { toast } from '@/store/ui';
import { Button } from '@/ui/Button';
import { Field, Input } from '@/ui/Input';
import { Modal } from '@/ui/Modal';

/** What the screen behind is filtered by: what to send, and how to say it. */
type Filters = { send: Record<string, string | undefined>; words: string[] };

const about: Record<ExportSheet, { label: string; blurb: string }> = {
  customers: { label: 'Customers', blurb: 'Everyone who ordered, with number, Instagram, address and spending' },
  leads: { label: 'Leads', blurb: 'People who messaged, asked or left a checkout, and have not ordered' },
  orders: { label: 'Orders', blurb: 'One row for each order, with items, address, payment and courier' },
};

/** The Download button of a list, and the window where the seller picks what goes in the file. */
export function DownloadExcel({ start, filters }: { start: ExportSheet; filters?: Filters }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button variant="secondary" className="sm:h-10" icon={<Download className="size-4" />} onClick={() => setOpen(true)}>
        Download
      </Button>
      <Modal open={open} onClose={() => setOpen(false)} title="Download in Excel">
        <Choices start={start} filters={filters} onDone={() => setOpen(false)} />
      </Modal>
    </>
  );
}

function Choices({ start, filters, onDone }: { start: ExportSheet; filters?: Filters; onDone: () => void }) {
  const { can } = useAccess();
  // the same switches the server asks for
  const offered = (
    [
      ['customers', can('customers')],
      ['leads', can('customers') && can('chats') && can('orders')],
      ['orders', can('orders', 'payments')],
    ] as const
  ).flatMap(([name, open]) => (open ? [name] : []));
  const [picked, setPicked] = useState<ExportSheet[]>(offered.filter((s) => s === start));
  const [filtered, setFiltered] = useState(true);
  const [from, setFrom] = useState('');
  const [to, setTo] = useState('');
  const [busy, setBusy] = useState(false);
  const all = picked.length === offered.length;
  const backwards = !!from && !!to && from > to;

  const get = async () => {
    setBusy(true);
    try {
      await downloadSheets(
        offered.filter((s) => picked.includes(s)),
        {
          ...(filtered && picked.includes(start) ? filters?.send : {}),
          ...(picked.includes('orders') ? { from: from || undefined, to: to || undefined } : {}),
        },
      );
      onDone();
    } catch (e) {
      toast('error', 'Could not download', e instanceof Error ? e.message : 'Try again.');
      setBusy(false);
    }
  };

  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        get();
      }}
      className="flex flex-col gap-5"
    >
      <fieldset>
        <legend className="sr-only">What to download</legend>
        <div className="flex items-center justify-between gap-4">
          <p className="text-ui text-mid">One file, with a sheet for each list you tick.</p>
          {offered.length > 1 && (
            <button
              type="button"
              onClick={() => setPicked(all ? [] : offered)}
              className="-my-3 shrink-0 py-3 text-ui font-medium text-jade-ink hover:underline"
            >
              {all ? 'Clear all' : 'Select all'}
            </button>
          )}
        </div>
        <ul className="mt-2 divide-y">
          {offered.map((name) => {
            const on = picked.includes(name);
            const { label, blurb } = about[name];
            return (
              <li key={name}>
                <label className="flex cursor-pointer items-start gap-3 py-3.5">
                  <input
                    type="checkbox"
                    className="mt-0.5 size-4 shrink-0 accent-jade-500"
                    checked={on}
                    onChange={(e) => setPicked((p) => (e.target.checked ? [...p, name] : p.filter((x) => x !== name)))}
                  />
                  <span className="min-w-0 text-sm font-medium text-hi">
                    {label}
                    <span className="block text-note font-normal leading-relaxed text-mid">{blurb}</span>
                  </span>
                </label>
                {on && name === start && !!filters?.words.length && (
                  <label className="mb-3.5 ml-7 flex cursor-pointer items-start gap-3">
                    <input
                      type="checkbox"
                      className="mt-0.5 size-4 shrink-0 accent-jade-500"
                      checked={filtered}
                      onChange={(e) => setFiltered(e.target.checked)}
                    />
                    <span className="min-w-0 break-words text-note leading-relaxed text-hi">
                      Only what the page shows now: {filters.words.join(', ')}
                    </span>
                  </label>
                )}
                {on && name === 'orders' && (
                  <div className="mb-3.5 ml-7 grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <Field label="From date">
                      <Input type="date" max={to || undefined} value={from} onChange={(e) => setFrom(e.target.value)} />
                    </Field>
                    <Field label="To date" error={backwards ? 'This is before the first date' : undefined}>
                      <Input type="date" min={from || undefined} value={to} onChange={(e) => setTo(e.target.value)} />
                    </Field>
                    <p className="text-note text-mid sm:col-span-2">Leave the dates empty to get every order.</p>
                  </div>
                )}
              </li>
            );
          })}
        </ul>
      </fieldset>
      <Button type="submit" loading={busy} disabled={picked.length === 0 || backwards} icon={<Download className="size-4" />}>
        {busy ? 'Making your file' : 'Download'}
      </Button>
    </form>
  );
}
