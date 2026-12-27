import { useEffect, useMemo, useRef, useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { ApiError } from '@/api/http';
import {
  importSheet,
  linkedPhoto,
  previewSheet,
  type ImportItem,
  type ImportPhoto,
  type ImportPreview,
  type ImportResult,
} from '@/api/imports';
import { uploadFile } from '@/api/uploads';
import { matchPhoto } from '@/lib/photoMatch';
import { toast } from '@/store/ui';

/** What one product page shows; the server keeps to the same number. */
export const MAX_PHOTOS = 12;
const MAX_SHEET = 4 << 20;

/** A photo picked on this device, and the product it is for ('' while nobody knows). */
export type PickedPhoto = { id: string; file: File; src: string; key: string; choice: string; byHand: boolean };

type Lost = { name: string; text: string };

export type ImportRun =
  | { stage: 'photos'; done: number; total: number }
  | { stage: 'products'; done: number; total: number }
  | { stage: 'lost'; lost: Lost[] } // some photos did not go up: the seller decides
  | { stage: 'stuck'; text: string; done: number; total: number }
  | { stage: 'done'; result: ImportResult };

type Job = { key: string; choice: string; product: string; source: () => Promise<string>; file: () => Promise<File> };

const sentence = (text: string) => text.charAt(0).toUpperCase() + text.slice(1) + (/[.!?]$/.test(text) ? '' : '.');
const reason = (e: unknown) => sentence(e instanceof Error ? e.message : 'Try again.');
const warnOnLeave = (e: BeforeUnloadEvent) => e.preventDefault();

const prints = new WeakMap<File, string>();

/** The same photo gives the same name whenever it is picked, so uploading a sheet again adds no photo twice. */
async function fingerprint(file: File) {
  let print = prints.get(file);
  if (!print) {
    print = `file:${file.name}:${file.size}:${file.lastModified}`; // a page without https has no digest
    if (crypto.subtle) {
      const sum = await crypto.subtle.digest('SHA-256', await file.arrayBuffer());
      print = `file:${Array.from(new Uint8Array(sum), (b) => b.toString(16).padStart(2, '0')).join('')}`;
    }
    prints.set(file, print);
  }
  return print;
}

/** The next products to save in one call: few enough to show progress, with no more photos than one request holds. */
function sliceEnd(items: ImportItem[], photos: Record<string, ImportPhoto[]>, from: number) {
  let to = from;
  for (let count = 0; to < items.length && to - from < 100; to++) {
    count += photos[items[to].key]?.length ?? 0;
    if (count > 1000 && to > from) break;
  }
  return to;
}

const isPhoto = (f: File) => f.type.startsWith('image/') || /\.(jpe?g|png|webp|gif|heic|heif)$/i.test(f.name);

/** What a sheet does when the stock of saved products is left alone. */
const withoutStock = (item: ImportItem): ImportItem => {
  const changes = item.changes.filter((c) => !c.stock);
  return { ...item, changes, action: item.action === 'update' && !changes.length ? 'same' : item.action };
};

/**
 * A sheet on its way into the store: read, checked, photos placed, saved.
 * It lives in the page, not the dialog, so closing the dialog loses nothing
 * and an import carries on behind it.
 */
export function useSheetImport(open: boolean) {
  const qc = useQueryClient();
  const [sheet, setSheet] = useState<File | null>(null);
  const [preview, setPreview] = useState<ImportPreview | null>(null);
  const [reading, setReading] = useState(false);
  const [error, setError] = useState('');
  const [photos, setPhotos] = useState<PickedPhoto[]>([]);
  const [keepStock, setKeepStock] = useState(false);
  const [run, setRun] = useState<ImportRun | null>(null);

  const watching = useRef(open);
  watching.current = open;
  const left = useRef(false); // on another page of the app: the import goes on, but there is nothing to come back to
  const readNo = useRef(0); // only the sheet picked last may answer
  const uploaded = useRef(new Map<string, string>()); // source → our address, so trying again sends only what is missing
  const stop = useRef(false);
  const progress = useRef({ from: 0, photos: {} as Record<string, ImportPhoto[]>, result: null as ImportResult | null });
  const picked = useRef(photos);
  picked.current = photos;
  useEffect(() => {
    left.current = false;
    return () => {
      left.current = true;
      watching.current = false;
      picked.current.forEach((p) => URL.revokeObjectURL(p.src));
    };
  }, []);

  const busy = run?.stage === 'photos' || run?.stage === 'products';

  const items = useMemo(
    () => (keepStock ? (preview?.items ?? []).map(withoutStock) : (preview?.items ?? [])),
    [preview, keepStock],
  );
  const photosOf = useMemo(() => {
    const by = new Map<string, PickedPhoto[]>();
    for (const p of photos) by.set(p.key, [...(by.get(p.key) ?? []), p]);
    return by;
  }, [photos]);

  const readSheet = async (file: File) => {
    if (busy) return;
    const mine = ++readNo.current;
    setError('');
    setRun(null);
    if (file.size > MAX_SHEET) {
      setPreview(null);
      setError(
        'This file is over 4 MB, usually because photos are pasted inside it. Delete the photos from the sheet and upload it again: you add them in the next step.',
      );
      return;
    }
    setReading(true);
    try {
      // a copy: the file on the seller's computer changes under us when they save it again
      const copy = new File([await file.arrayBuffer()], file.name);
      const next = await previewSheet(copy);
      if (mine !== readNo.current) return;
      const names = new Map(preview?.items.map((i) => [i.key, i.name.toLowerCase()]));
      setPhotos((all) =>
        all.map((p) => {
          if (p.byHand) {
            const same =
              next.items.find((i) => i.key === p.key) ?? next.items.find((i) => i.name.toLowerCase() === names.get(p.key));
            if (same) return { ...p, key: same.key, choice: same.choices.includes(p.choice) ? p.choice : '' };
          }
          return { ...p, byHand: false, key: '', choice: '', ...matchPhoto(p.file.name, next.items) };
        }),
      );
      setSheet(copy);
      setPreview(next);
      setKeepStock(false);
    } catch (e) {
      if (mine !== readNo.current) return;
      setPreview(null);
      setError(e instanceof ApiError ? reason(e) : 'This file could not be opened. Choose it again.');
    } finally {
      if (mine === readNo.current) setReading(false);
    }
  };

  /** Photos for one product, or for whichever products their names say. */
  const addPhotos = (files: File[], item?: ImportItem) => {
    const good = files.filter(isPhoto);
    if (good.length < files.length) toast('error', 'Some files are not photos', 'Only photos can be added here.');
    const same = (a: File, b: File) => a.name === b.name && a.size === b.size && a.lastModified === b.lastModified;
    const fresh = good
      .sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }))
      .map((file): PickedPhoto => {
        const found = matchPhoto(file.name, item ? [item] : (preview?.items ?? []));
        return {
          id: crypto.getRandomValues(new Uint32Array(2)).join('-'),
          file,
          src: URL.createObjectURL(file),
          key: item?.key ?? found?.key ?? '',
          choice: found?.choice ?? '',
          byHand: !!item,
        };
      })
      .filter((p, i, all) => {
        const twice = [...picked.current, ...all.slice(0, i)].some((q) => q.key === p.key && same(q.file, p.file));
        if (twice) URL.revokeObjectURL(p.src);
        return !twice;
      });
    if (fresh.length) setPhotos((all) => [...all, ...fresh]);
  };

  /** A photo given a product goes after the ones it has: the first one is the cover. */
  const placePhoto = (id: string, to: { key?: string; choice?: string }) =>
    setPhotos((all) => {
      const placed = all.map((p) => (p.id === id ? { ...p, ...to, byHand: true } : p));
      return to.key ? [...placed.filter((p) => p.id !== id), ...placed.filter((p) => p.id === id)] : placed;
    });

  const removePhotos = (ids: string[]) =>
    setPhotos((all) =>
      all.filter((p) => {
        if (!ids.includes(p.id)) return true;
        URL.revokeObjectURL(p.src);
        return false;
      }),
    );

  const reset = () => {
    readNo.current++;
    picked.current.forEach((p) => URL.revokeObjectURL(p.src));
    uploaded.current.clear();
    setSheet(null);
    setPreview(null);
    setPhotos([]);
    setError('');
    setRun(null);
    setReading(false);
  };

  const saveProducts = async (lost = 0) => {
    if (!sheet) return;
    const p = progress.current;
    setRun({ stage: 'products', done: p.from, total: items.length });
    window.addEventListener('beforeunload', warnOnLeave);
    try {
      for (;;) {
        const to = sliceEnd(items, p.photos, p.from);
        const here = items.slice(p.from, to).filter((i) => p.photos[i.key]);
        const res = await importSheet(sheet, {
          photos: Object.fromEntries(here.map((i) => [i.key, p.photos[i.key]])),
          keepStock,
          from: p.from,
          to,
        });
        p.result = p.result
          ? {
              ...res,
              created: p.result.created + res.created,
              updated: p.result.updated + res.updated,
              same: p.result.same + res.same,
              skipped: p.result.skipped + res.skipped,
              failed: [...p.result.failed, ...res.failed],
            }
          : res;
        p.from = res.next;
        if (res.next >= res.total) break;
        setRun({ stage: 'products', done: res.next, total: res.total });
      }
      setRun({ stage: 'done', result: p.result });
      if (watching.current) return;
      const { created, updated, failed } = p.result;
      const missed = [lost && `Photos not added: ${lost}.`, failed.length && `Not saved: ${failed.length}.`].filter(Boolean);
      toast(missed.length ? 'info' : 'success', 'Import done', [`${created} added, ${updated} updated.`, ...missed].join(' '));
    } catch (e) {
      setRun({ stage: 'stuck', text: reason(e), done: p.from, total: items.length });
      if (left.current) toast('error', 'The import stopped', 'Upload the sheet again to finish. Nothing is added twice.');
      else if (!watching.current) toast('error', 'The import stopped', 'Open Bulk import to carry on.');
    } finally {
      window.removeEventListener('beforeunload', warnOnLeave);
      qc.invalidateQueries({ queryKey: ['products'] });
      qc.invalidateQueries({ queryKey: ['business'] }); // a first service changes what the shop sells
    }
  };

  /** Copies the photos in, then saves. `without` goes on when some photos cannot be had. */
  const save = async (without = false) => {
    if (busy || !preview) return;
    stop.current = false;
    progress.current = { from: 0, photos: {}, result: null };
    const jobs: Job[] = [];
    const ready: Record<string, ImportPhoto[]> = progress.current.photos;
    for (const item of items) {
      if (item.action === 'problem') continue;
      const all: Job[] = [
        ...item.links.map((l) => ({
          key: item.key,
          choice: l.choice ?? '',
          product: item.name,
          source: async () => l.url,
          file: () => linkedPhoto(l.url),
          ours: l.ours,
        })),
        ...(photosOf.get(item.key) ?? []).map((p) => ({
          key: item.key,
          choice: p.choice,
          product: item.name,
          source: () => fingerprint(p.file),
          file: async () => p.file,
        })),
      ];
      jobs.push(...all.slice(0, Math.max(0, MAX_PHOTOS - item.photos)));
      item.links.filter((l) => l.ours).forEach((l) => uploaded.current.set(l.url, l.url));
    }

    const lost: Lost[] = [];
    const urls: string[] = [];
    let done = 0;
    let at = 0;
    const worker = async () => {
      while (at < jobs.length && !stop.current) {
        const n = at++;
        const job = jobs[n];
        try {
          const source = await job.source();
          let url = uploaded.current.get(source);
          if (!url && !without) {
            url = await uploadFile(await job.file(), source);
            uploaded.current.set(source, url);
          }
          if (url) urls[n] = url;
        } catch (e) {
          lost.push({ name: job.product, text: reason(e) });
        }
        setRun({ stage: 'photos', done: ++done, total: jobs.length });
      }
    };
    if (jobs.length) {
      setRun({ stage: 'photos', done: 0, total: jobs.length });
      window.addEventListener('beforeunload', warnOnLeave);
      await Promise.all([worker(), worker(), worker()]);
      window.removeEventListener('beforeunload', warnOnLeave);
    }
    if (stop.current) return setRun(null);
    // in the order they were given, whichever arrived first
    jobs.forEach((job, n) => urls[n] && (ready[job.key] ??= []).push({ url: urls[n], choice: job.choice }));
    if (lost.length && !left.current) {
      setRun({ stage: 'lost', lost });
      if (!watching.current) toast('error', 'Some photos were not added', 'Open Bulk import to carry on.');
      return;
    }
    await saveProducts(lost.length);
  };

  return {
    sheet, preview, items, reading, error, photos, photosOf, keepStock, run, busy,
    readSheet, addPhotos, placePhoto, removePhotos, setKeepStock, save, reset,
    carryOn: () => saveProducts(),
    stopPhotos: () => (stop.current = true),
    backToCheck: () => setRun(null),
  };
}

export type SheetImport = ReturnType<typeof useSheetImport>;
