import { useMemo, useRef, useState, type ReactNode } from 'react';
import { ArrowRight, FileUp, ImagePlus, X } from 'lucide-react';
import type { ImportChange, ImportItem } from '@/api/imports';
import { cn } from '@/lib/cn';
import { Button } from '@/ui/Button';
import { buttonLink } from '@/ui/buttonLink';
import { Input, Select } from '@/ui/Input';
import { NoPhoto } from '@/ui/NoPhoto';
import { Switch } from '@/ui/Switch';
import { Tabs } from '@/ui/Tabs';
import { ImportHelp } from './ImportHelp';
import { MAX_PHOTOS, type PickedPhoto, type SheetImport } from './useSheetImport';

type Action = ImportItem['action'];

const tabNames: Record<Action, string> = { problem: 'To fix', new: 'New', update: 'Updates', same: 'No change' };
const PAGE = 25;

/** The hidden file input inside a label. Phones hide files whose type they do not know, so every name a sheet goes by is listed. */
export function SheetInput({ onFile, disabled }: { onFile: (file: File) => void; disabled?: boolean }) {
  return (
    <input
      type="file"
      accept=".xlsx,.csv,.xls,application/vnd.openxmlformats-officedocument.spreadsheetml.sheet,application/vnd.ms-excel,text/csv,text/comma-separated-values"
      className="sr-only"
      disabled={disabled}
      onChange={(e) => {
        const file = e.target.files?.[0];
        e.target.value = ''; // the same sheet can be picked again once it is corrected
        if (file) onFile(file);
      }}
    />
  );
}

/** What the sheet will do, product by product, and the photos that go with it. */
export function ImportReview({ sheet }: { sheet: SheetImport }) {
  const { preview, items, photosOf } = sheet;
  const by = useMemo(() => {
    const groups: Record<Action, ImportItem[]> = { problem: [], new: [], update: [], same: [] };
    items.forEach((i) => groups[i.action].push(i));
    return groups;
  }, [items]);
  const tabs = (Object.keys(tabNames) as Action[]).filter((a) => by[a].length);
  const [chosen, setChosen] = useState<Action | null>(null);
  const tab = chosen && by[chosen].length ? chosen : tabs[0];
  const [shown, setShown] = useState(PAGE);
  const [search, setSearch] = useState('');
  const wanted = search.trim().toLowerCase();
  const list = wanted
    ? by[tab].filter((i) => i.name.toLowerCase().includes(wanted) || i.code.toLowerCase().includes(wanted))
    : by[tab];

  const withPhotos = by.same.filter((i) => i.links.length || photosOf.get(i.key)?.length).length;
  const updates = by.update.length + withPhotos;
  const stockMoves = (preview?.items ?? []).filter((i) => i.changes.some((c) => c.stock)).length;
  const what =
    by.new.length && updates
      ? `Add ${by.new.length}, update ${updates}`
      : by.new.length
        ? `Add ${by.new.length} ${noun(preview!.kind, by.new.length)}`
        : `Update ${updates} ${noun(preview!.kind, updates)}`;
  const nothing = !by.new.length && !updates;

  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <p className="min-w-0 break-words text-ui text-mid">
          {sheet.sheet?.name}
          {preview!.others.length > 0 && `, tab "${preview!.tab}"`}
        </p>
        <label className={cn(buttonLink('secondary'), 'cursor-pointer', sheet.reading && 'pointer-events-none opacity-45')}>
          <FileUp className="size-4" />
          {sheet.reading ? 'Reading your sheet' : by.problem.length ? 'Upload the fixed sheet' : 'Change the sheet'}
          <SheetInput disabled={sheet.reading} onFile={sheet.readSheet} />
        </label>
      </div>

      <Notices sheet={sheet} />
      <Photos sheet={sheet} />

      {stockMoves > 0 && (
        <div className="flex items-center justify-between gap-4 rounded-md bg-field/4 px-3.5 py-3">
          <div>
            <p className="text-ui font-medium text-hi">Change stock too</p>
            <p className="text-note text-mid">
              {stockMoves === 1 ? '1 saved product gets' : `${stockMoves} saved products get`} the stock in this sheet. Turn this off
              if you made the sheet before your latest orders.
            </p>
          </div>
          <Switch checked={!sheet.keepStock} onChange={(on) => sheet.setKeepStock(!on)} label="Change stock too" />
        </div>
      )}

      <div>
        <div className="flex flex-wrap items-center gap-3">
          <Tabs
            tabs={tabs.map((a) => ({ value: a, label: tabNames[a], count: by[a].length }))}
            value={tab}
            onChange={(a) => {
              setChosen(a);
              setShown(PAGE);
            }}
            className="max-w-full"
          />
          {items.length > PAGE && (
            <Input
              value={search}
              onChange={(e) => {
                setSearch(e.target.value);
                setShown(PAGE);
              }}
              placeholder="Search name or code"
              aria-label="Search the sheet"
              className="rounded-full sm:h-10 sm:w-52"
            />
          )}
        </div>
        {tab === 'problem' && (
          <p className="mt-3 text-ui text-mid">
            Fix these rows in your sheet, save it and upload it again. If you go on now, only these are left out.
          </p>
        )}
        <ul className="mt-1 divide-y">
          {list.slice(0, shown).map((item) => (
            <ItemRow key={item.key} item={item} sheet={sheet} photos={photosOf.get(item.key) ?? []} />
          ))}
        </ul>
        {!list.length && <p className="py-8 text-center text-ui text-mid">No {tabNames[tab].toLowerCase()} rows match your search.</p>}
        {list.length > shown && (
          <div className="flex justify-center pt-3">
            <Button variant="secondary" onClick={() => setShown(shown + PAGE)}>
              Show {Math.min(PAGE, list.length - shown)} more
            </Button>
          </div>
        )}
      </div>

      <ImportHelp kinds={[preview!.kind]} />

      <div className="sticky -bottom-5 z-10 -mx-5 -mb-5 flex flex-wrap items-center gap-x-4 gap-y-2 border-t bg-surface px-5 py-3.5 sm:rounded-b-xl">
        <Button onClick={() => sheet.save()} disabled={nothing || sheet.reading} className="w-full sm:w-auto">
          {nothing ? 'Nothing to save' : what}
        </Button>
        {by.problem.length > 0 && !nothing && (
          <p className="text-note text-mid">
            {by.problem.length} to fix {by.problem.length === 1 ? 'is' : 'are'} left out for now.
          </p>
        )}
      </div>
    </>
  );
}

const noun = (kind: string, n: number) => (n === 1 ? kind : `${kind}s`);

/** What the sheet holds that will not go in, so nobody thinks it did. */
function Notices({ sheet }: { sheet: SheetImport }) {
  const { ignored, others, pasted } = sheet.preview!;
  const lines = [
    ignored.length > 0 &&
      `${ignored.length === 1 ? 'This column is' : 'These columns are'} not used: ${ignored.join(', ')}. If buyers choose from it, rename it "Option: ${ignored[0]}".`,
    others.length > 0 && `Only one tab was read. To add ${others.join(', ')} too, upload ${others.length === 1 ? 'it' : 'each'} as a separate sheet.`,
    pasted && 'Photos pasted inside a sheet cannot be read. Add them below.',
  ].filter(Boolean);
  if (!lines.length) return null;
  return (
    <ul className="flex flex-col gap-1.5 rounded-md bg-gold-400/10 px-3.5 py-3 text-ui text-hi ring-1 ring-inset ring-gold-400/22">
      {lines.map((l) => (
        <li key={String(l)}>{l}</li>
      ))}
    </ul>
  );
}

function PhotoInput({ onFiles }: { onFiles: (files: File[]) => void }) {
  return (
    <input
      type="file"
      accept="image/*"
      multiple
      className="sr-only"
      onChange={(e) => {
        const files = Array.from(e.target.files ?? []);
        e.target.value = '';
        if (files.length) onFiles(files);
      }}
    />
  );
}

/** Many photos at once: the ones named after a product find it, the rest are placed by hand. */
function Photos({ sheet }: { sheet: SheetImport }) {
  const { photos, photosOf, items } = sheet;
  const one = sheet.preview!.kind;
  const [shown, setShown] = useState(5);
  const loose = photosOf.get('') ?? [];
  const placed = photos.length - loose.length;
  const label = items.find((i) => i.code)?.code || items.find((i) => i.name)?.name || one;
  // built once: every loose photo offers the whole sheet
  const products = useMemo(
    () =>
      items.map((i) => (
        <option key={i.key} value={i.key}>
          {i.code ? `${i.name} (${i.code})` : i.name}
        </option>
      )),
    [items],
  );
  return (
    <section className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-3">
        <div className="min-w-0 flex-1 basis-64">
          <h3 className="text-title font-semibold tracking-snug text-hi">Photos</h3>
          <p className="mt-0.5 text-ui text-mid">
            {photos.length
              ? `${placed} of ${photos.length} ${photos.length === 1 ? 'photo has' : 'photos have'} a ${one}.`
              : `Named like ${label}-1.jpg? Pick them all here and each finds its ${one}. If not, use Add photos next to a ${one}, or add them later.`}
          </p>
        </div>
        <label className={cn(buttonLink('secondary'), 'cursor-pointer')}>
          <ImagePlus className="size-4" />
          {photos.length ? 'Pick more' : 'Pick many photos'}
          <PhotoInput onFiles={(files) => sheet.addPhotos(files)} />
        </label>
      </div>
      {loose.length > 0 && (
        <div className="rounded-md bg-field/4 px-3.5 py-3">
          <div className="flex items-center justify-between gap-4">
            <p className="text-ui font-medium text-hi">
              {loose.length === 1 ? `Which ${one} is this photo for?` : `Which ${one}s are these ${loose.length} photos for?`}
            </p>
            <Button variant="ghost" size="sm" onClick={() => sheet.removePhotos(loose.map((p) => p.id))}>
              Remove {loose.length === 1 ? 'it' : 'all'}
            </Button>
          </div>
          <ul className="mt-2 flex flex-col gap-2">
            {loose.slice(0, shown).map((p) => (
              <li key={p.id} className="flex items-center gap-3">
                <Thumb photo={p} />
                <div className="min-w-0 flex-1 sm:flex sm:items-center sm:gap-3">
                  <p className="truncate pb-1 text-note text-mid sm:flex-1 sm:pb-0">{p.file.name}</p>
                  <div className="sm:w-64">
                    <Select value="" onChange={(e) => sheet.placePhoto(p.id, { key: e.target.value })} aria-label={`Which ${one} ${p.file.name} is for`}>
                      <option value="" disabled>
                        Choose a {one}
                      </option>
                      {products}
                    </Select>
                  </div>
                </div>
              </li>
            ))}
          </ul>
          {loose.length > shown && (
            <Button variant="ghost" size="sm" className="mt-2" onClick={() => setShown(shown + 5)}>
              Show {Math.min(5, loose.length - shown)} more
            </Button>
          )}
          <p className="mt-2 text-note text-low">Photos without a {one} are not added.</p>
        </div>
      )}
    </section>
  );
}

function Thumb({ photo, children }: { photo: PickedPhoto; children?: ReactNode }) {
  const [broken, setBroken] = useState(false); // a format this browser cannot show; the upload says so if it cannot take it either
  return (
    <span className="relative block size-14 shrink-0 overflow-hidden rounded-sm hairline">
      {broken ? (
        <NoPhoto name={photo.file.name} size="xs" />
      ) : (
        <img src={photo.src} alt={photo.file.name} loading="lazy" decoding="async" className="size-full object-cover" onError={() => setBroken(true)} />
      )}
      {children}
    </span>
  );
}

const LINES = 4;

function ItemRow({ item, sheet, photos }: { item: ImportItem; sheet: SheetImport; photos: PickedPhoto[] }) {
  const [all, setAll] = useState(false);
  const label = useRef<HTMLLabelElement>(null);
  const cover = item.cover || photos[0]?.src || item.links[0]?.url;
  const total = item.photos + item.links.length + photos.length;
  const changes = all ? item.changes : item.changes.slice(0, LINES);
  return (
    <li className="flex gap-3 py-3.5">
      <span className="block size-12 shrink-0 overflow-hidden rounded-sm hairline">
        <Cover key={cover} src={cover} name={item.name} />
      </span>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-baseline gap-x-3">
          <p className="min-w-0 break-words text-copy font-semibold text-hi">{item.name || `Row ${item.row}`}</p>
          {item.price && item.action !== 'problem' && <p className="text-ui text-hi tnum">{item.price}</p>}
          {item.code && item.code !== item.name && <p className="text-note text-low">{item.code}</p>}
        </div>

        {item.issues.length > 0 && (
          <ul className="mt-1 flex flex-col gap-1 text-ui">
            {item.issues.map((issue, i) => (
              <li key={i} className="text-danger-ink">
                <span className="font-semibold">
                  Row {issue.row}
                  {issue.column && `, ${issue.column}`}:
                </span>{' '}
                {issue.text}
              </li>
            ))}
          </ul>
        )}

        {changes.length > 0 && (
          <ul className="mt-1 flex flex-col gap-0.5 text-ui">
            {changes.map((c, i) => (
              <Change key={i} change={c} saved={item.action === 'update'} />
            ))}
          </ul>
        )}
        {item.changes.length > LINES && (
          <button
            type="button"
            onClick={() => setAll(!all)}
            className="-mx-2 inline-flex min-h-11 items-center rounded-sm px-2 text-ui font-medium text-jade-ink hover:underline sm:min-h-8"
          >
            {all ? 'Show less' : `Show ${item.changes.length - LINES} more`}
          </button>
        )}
        {item.notes.map((n) => (
          <p key={n} className="mt-1 text-note text-gold-ink">
            {n}
          </p>
        ))}

        {item.action !== 'problem' && (
          <div className="mt-2 flex flex-wrap items-end gap-2">
            {photos.map((p) => (
              <div key={p.id} className="flex flex-col gap-1">
                <Thumb photo={p}>
                  <button
                    type="button"
                    aria-label={`Remove ${p.file.name}`}
                    onClick={() => {
                      sheet.removePhotos([p.id]);
                      label.current?.querySelector('input')?.focus(); // the button under the finger is gone
                    }}
                    className="absolute inset-0 flex items-start justify-end p-1 text-white"
                  >
                    <span className="rounded-full bg-black/60 p-1">
                      <X className="size-3" />
                    </span>
                  </button>
                </Thumb>
                {item.choices.length > 1 && (
                  <Select
                    value={p.choice}
                    onChange={(e) => sheet.placePhoto(p.id, { choice: e.target.value })}
                    aria-label={`What ${p.file.name} shows`}
                    className="w-28"
                  >
                    <option value="">Any colour</option>
                    {item.choices.map((c) => (
                      <option key={c}>{c}</option>
                    ))}
                  </Select>
                )}
              </div>
            ))}
            <label
              ref={label}
              className="-ml-3 inline-flex min-h-11 cursor-pointer items-center gap-1.5 rounded-full px-3 text-ui font-medium text-mid transition-colors duration-micro focus-within:bg-field/7 hover:bg-field/7 hover:text-hi sm:min-h-9"
            >
              <ImagePlus className="size-4" />
              {total ? 'Add more photos' : 'Add photos'}
              <PhotoInput onFiles={(files) => sheet.addPhotos(files, item)} />
            </label>
            {item.photos + item.links.length > 0 && (
              <p className="self-center text-note text-low">
                {[item.photos && `${item.photos} saved`, item.links.length && `${item.links.length} from links`].filter(Boolean).join(', ')}
              </p>
            )}
          </div>
        )}
        {total > MAX_PHOTOS && (
          <p className="mt-1 text-note text-gold-ink">
            One product can have {MAX_PHOTOS} photos. The last {total - MAX_PHOTOS} will not be added.
          </p>
        )}
      </div>
    </li>
  );
}

function Cover({ src, name }: { src?: string; name: string }) {
  const [broken, setBroken] = useState(false);
  if (!src || broken) return <NoPhoto name={name} size="xs" />;
  return <img src={src} alt="" loading="lazy" decoding="async" className="size-full object-cover" onError={() => setBroken(true)} />;
}

function Change({ change, saved }: { change: ImportChange; saved: boolean }) {
  return (
    <li className="flex flex-wrap items-baseline gap-x-1.5">
      <span className="text-mid">{change.field}</span>
      {change.from && (
        <>
          <span className="line-clamp-2 min-w-0 break-words text-low tnum">{change.from}</span>
          <ArrowRight aria-label="changes to" className="size-3 shrink-0 self-center text-low" />
        </>
      )}
      <span className={cn('line-clamp-2 min-w-0 break-words text-hi tnum', saved && 'font-medium')}>{change.to}</span>
    </li>
  );
}
