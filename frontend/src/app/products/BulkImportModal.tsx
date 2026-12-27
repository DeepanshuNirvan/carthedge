import { useState, type ReactNode } from 'react';
import { Download, FileUp } from 'lucide-react';
import { downloadCatalog, downloadTemplate } from '@/api/imports';
import type { ItemKind, Sells } from '@/api/types';
import { cn } from '@/lib/cn';
import { toast } from '@/store/ui';
import { Button } from '@/ui/Button';
import { Modal } from '@/ui/Modal';
import { Progress } from '@/ui/Progress';
import { Spinner } from '@/ui/Spinner';
import { Stepper } from '@/ui/Stepper';
import { SuccessMark } from '@/ui/SuccessMark';
import { ImportHelp } from './ImportHelp';
import { ImportReview, SheetInput } from './ImportReview';
import { useSheetImport, type ImportRun, type SheetImport } from './useSheetImport';

const count = (n: number, one: string, many = `${one}s`) => `${n.toLocaleString('en-IN')} ${n === 1 ? one : many}`;

export function BulkImportModal({
  open,
  onClose,
  sells,
  hasProducts,
}: {
  open: boolean;
  onClose: () => void;
  sells: Sells | undefined;
  hasProducts: boolean;
}) {
  const sheet = useSheetImport(open);
  const { preview, run } = sheet;
  const step = run?.stage === 'done' ? 3 : preview ? 1 : 0;

  // once it is done, closing starts afresh; anything unfinished is still here next time
  const close = () => {
    onClose();
    if (run?.stage === 'done') sheet.reset();
  };

  return (
    <Modal open={open} onClose={close} title="Bulk import" wide>
      <div className="flex flex-col gap-5">
        <Stepper steps={['Fill the sheet', 'Check it', 'Done']} current={step} />
        {run ? (
          <RunStep run={run} sheet={sheet} onClose={close} />
        ) : preview ? (
          <ImportReview sheet={sheet} />
        ) : (
          <SheetStep sheet={sheet} sells={sells} hasProducts={hasProducts} />
        )}
      </div>
    </Modal>
  );
}

function DownloadButton({ children, variant = 'secondary', get }: { children: ReactNode; variant?: 'secondary' | 'ghost'; get: () => Promise<void> }) {
  const [busy, setBusy] = useState(false);
  const download = async () => {
    setBusy(true);
    await get().catch((e) => toast('error', 'Download failed', e instanceof Error ? e.message : 'Try again.'));
    setBusy(false);
  };
  return (
    <Button variant={variant} loading={busy} icon={<Download className="size-4" />} onClick={download}>
      {children}
    </Button>
  );
}

const sample = [
  ['Cotton Kurti', 'S', 'Pink', '899', '5'],
  ['Cotton Kurti', 'M', 'Pink', '899', '8'],
  ['Cotton Kurti', 'M', 'Blue', '949', '3'],
  ['Jhumka', '', '', '349', '25'],
];

function SheetStep({ sheet, sells, hasProducts }: { sheet: SheetImport; sells: Sells | undefined; hasProducts: boolean }) {
  const kinds: ItemKind[] = sells === 'services' ? ['service'] : sells === 'both' ? ['product', 'service'] : ['product'];
  const [over, setOver] = useState(false);
  return (
    <>
      <section className="flex flex-col gap-3">
        <div>
          <h3 className="text-title font-semibold tracking-snug text-hi">Fill our sheet</h3>
          <p className="mt-1 text-ui text-mid">
            Open it in Excel, Google Sheets or WPS and write one {kinds[0]} in each row. It has an example and a guide inside.
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          {kinds.map((kind) => (
            <DownloadButton key={kind} get={() => downloadTemplate(kind)}>
              Get the {kind}s sheet
            </DownloadButton>
          ))}
        </div>
        {kinds[0] === 'product' && (
          <figure>
            <table className="w-full table-fixed text-left text-note">
              <thead>
                <tr className="text-low">
                  {['Name', 'Size', 'Colour', 'Price', 'Stock'].map((h, i) => (
                    <th key={h} className={cn('py-1.5 pr-2 font-medium', i === 0 && 'w-2/5')}>
                      {h}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody className="tnum text-mid">
                {sample.map((row) => (
                  <tr key={row.join()} className="border-t">
                    {row.map((cell, i) => (
                      <td key={i} className={cn('truncate py-1.5 pr-2', i === 0 && 'text-hi')}>
                        {cell}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
            <figcaption className="mt-2 text-note text-low">
              A product with sizes or colours gets one row for each. Every row can have its own price and stock.
            </figcaption>
          </figure>
        )}
        <ImportHelp kinds={kinds} />
      </section>

      <section className="flex flex-col gap-3">
        <h3 className="text-title font-semibold tracking-snug text-hi">Upload it</h3>
        <label
          onDragOver={(e) => {
            e.preventDefault();
            setOver(true);
          }}
          onDragLeave={() => setOver(false)}
          onDrop={(e) => {
            e.preventDefault(); // or the browser leaves the app to open the file
            setOver(false);
            if (e.dataTransfer.files[0] && !sheet.reading) sheet.readSheet(e.dataTransfer.files[0]);
          }}
          className={cn(
            'relative flex cursor-pointer flex-col items-center gap-1.5 rounded-lg border border-dashed px-4 py-7 text-center transition-colors duration-micro',
            'hover:border-jade-500 hover:bg-jade-500/5 focus-within:border-jade-500 focus-within:bg-jade-500/5',
            over && 'border-jade-500 bg-jade-500/5',
          )}
        >
          {sheet.reading ? <Spinner className="size-6 text-jade-ink" /> : <FileUp className="size-6 text-jade-ink" />}
          <span className="text-ui font-semibold text-hi" role="status">
            {sheet.reading ? 'Reading your sheet' : 'Choose your filled sheet'}
          </span>
          <span className="text-note text-low">Excel (.xlsx) or CSV. You check everything before it is saved.</span>
          <SheetInput disabled={sheet.reading} onFile={sheet.readSheet} />
        </label>
        {sheet.error && (
          <p role="alert" className="rounded-md bg-danger/12 px-3.5 py-2.5 text-ui text-danger-ink">
            {sheet.error}
          </p>
        )}
      </section>

      {hasProducts && (
        <section className="flex flex-col items-start gap-2 border-t pt-4 sm:flex-row sm:items-center sm:justify-between sm:gap-6">
          <p className="text-ui text-mid">
            To change prices or stock, get a sheet of what you already have, edit it and upload it back.
          </p>
          <div className="-ml-5 flex shrink-0 flex-wrap sm:-mr-5 sm:ml-0">
            {kinds.map((kind) => (
              <DownloadButton key={kind} variant="ghost" get={() => downloadCatalog(kind)}>
                My {kind}s
              </DownloadButton>
            ))}
          </div>
        </section>
      )}
    </>
  );
}

const Actions = ({ children }: { children: ReactNode }) => <div className="flex flex-wrap gap-3">{children}</div>;

function RunStep({ run, sheet, onClose }: { run: ImportRun; sheet: SheetImport; onClose: () => void }) {
  if (run.stage === 'photos' || run.stage === 'products') {
    const what = run.stage === 'photos' ? 'Adding photos' : 'Saving products';
    return (
      <div className="flex flex-col gap-4 py-6">
        <div className="flex items-baseline justify-between gap-4">
          <h3 className="text-title font-semibold tracking-snug text-hi" role="status">
            {what}
          </h3>
          <p className="text-ui text-mid tnum">
            {run.done.toLocaleString('en-IN')} of {run.total.toLocaleString('en-IN')}
          </p>
        </div>
        <Progress value={run.done} max={run.total} label={what} valueText={`${run.done} of ${run.total}`} />
        <p className="text-ui text-mid">You can close this window and keep working. Leave CartHedge open until it is done.</p>
        {run.stage === 'photos' && (
          <Actions>
            <Button variant="secondary" onClick={sheet.stopPhotos}>
              Stop
            </Button>
          </Actions>
        )}
      </div>
    );
  }

  if (run.stage === 'lost') {
    return (
      <div className="flex flex-col gap-4">
        <div>
          <h3 className="text-title font-semibold tracking-snug text-hi" role="alert">
            {count(run.lost.length, 'photo')} could not be added
          </h3>
          <p className="mt-1 text-ui text-mid">
            Nothing is saved yet. Try again, or go on and add {run.lost.length === 1 ? 'it' : 'them'} to the product later.
          </p>
        </div>
        <Failures list={run.lost} />
        <Actions>
          <Button onClick={() => sheet.save()}>Try again</Button>
          <Button variant="secondary" onClick={() => sheet.save(true)}>
            Go on without {run.lost.length === 1 ? 'it' : 'them'}
          </Button>
          <Button variant="ghost" onClick={sheet.backToCheck}>
            Back
          </Button>
        </Actions>
      </div>
    );
  }

  if (run.stage === 'stuck') {
    return (
      <div className="flex flex-col gap-4">
        <div>
          <h3 className="text-title font-semibold tracking-snug text-hi" role="alert">
            The import stopped at {run.done.toLocaleString('en-IN')} of {run.total.toLocaleString('en-IN')}
          </h3>
          <p className="mt-1 text-ui text-mid">{run.text} What is saved stays, and nothing is added twice.</p>
        </div>
        <Actions>
          <Button onClick={sheet.carryOn}>Carry on</Button>
          <Button variant="ghost" onClick={sheet.backToCheck}>
            Back
          </Button>
        </Actions>
      </div>
    );
  }

  const { created, updated, same, skipped, failed } = run.result;
  const saved = created + updated;
  const parts = [created && `${count(created, 'item')} added`, updated && `${count(updated, 'item')} updated`, same && `${count(same, 'item')} already up to date`];
  return (
    <div className="flex flex-col gap-5 py-2">
      <div className="flex flex-col items-center gap-3 text-center">
        {saved > 0 && <SuccessMark />}
        <h3 className="text-title font-semibold tracking-snug text-hi" role="status">
          {parts.filter(Boolean).join(', ') || 'Nothing was saved'}
        </h3>
        {skipped > 0 && (
          <p className="max-w-md text-ui text-mid">
            {count(skipped, 'item')} with problems {skipped === 1 ? 'was' : 'were'} left out. Fix {skipped === 1 ? 'it' : 'them'} in
            your sheet and upload the whole sheet again: nothing is added twice.
          </p>
        )}
      </div>
      {failed.length > 0 && (
        <div className="flex flex-col gap-2">
          <p className="text-ui font-semibold text-hi">{count(failed.length, 'item')} did not save</p>
          <Failures list={failed} />
        </div>
      )}
      <div className="flex flex-wrap justify-center gap-3">
        <Button onClick={onClose}>See my catalog</Button>
        <Button variant="secondary" onClick={sheet.reset}>
          Upload another sheet
        </Button>
      </div>
    </div>
  );
}

function Failures({ list }: { list: { name: string; text: string }[] }) {
  return (
    <ul className="max-h-60 divide-y overflow-y-auto overscroll-contain text-ui">
      {list.map((f, i) => (
        <li key={i} className="flex flex-col py-2 sm:flex-row sm:justify-between sm:gap-6">
          <span className="min-w-0 break-words text-hi">{f.name}</span>
          <span className="text-danger-ink sm:text-right">{f.text}</span>
        </li>
      ))}
    </ul>
  );
}
