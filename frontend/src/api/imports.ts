import { download, request, requestBlob } from './http';
import type { ItemKind } from './types';

export type ImportChange = {
  field: string;
  from?: string;
  to: string;
  /** a count the sheet would overwrite on a product already in the store */
  stock?: boolean;
};

export type ImportItem = {
  key: string;
  row: number;
  name: string;
  code: string;
  kind: ItemKind;
  action: 'new' | 'update' | 'same' | 'problem';
  price: string;
  cover: string;
  /** photos already saved on it */
  photos: number;
  /** the colours a photo can belong to */
  choices: string[];
  changes: ImportChange[];
  notes: string[];
  links: { url: string; choice?: string; ours?: boolean }[];
  issues: { row?: number; column?: string; text: string }[];
};

export type ImportPreview = {
  kind: ItemKind;
  items: ImportItem[];
  tab: string;
  /** tabs that also hold products and were not read */
  others: string[];
  /** columns nothing was read from */
  ignored: string[];
  /** photos are pasted inside the file: they are not read */
  pasted: boolean;
};

export type ImportPhoto = { url: string; choice: string };

export type ImportResult = {
  created: number;
  updated: number;
  same: number;
  skipped: number;
  failed: { name: string; text: string }[];
  /** where the next call carries on; equal to total when it is all done */
  next: number;
  total: number;
};

const form = (file: File) => {
  const formData = new FormData();
  formData.append('file', file);
  return formData;
};

/** What a sheet would do. Nothing is saved. */
export const previewSheet = (file: File) =>
  request<ImportPreview>('/api/v1/products/import/preview', { method: 'POST', formData: form(file) });

/** Saves products `from` up to `to` of the sheet; a long one takes several calls. */
export function importSheet(
  file: File,
  opts: { photos: Record<string, ImportPhoto[]>; keepStock: boolean; from: number; to: number },
) {
  const formData = form(file);
  formData.append('photos', JSON.stringify(opts.photos));
  formData.append('keepStock', String(opts.keepStock));
  formData.append('from', String(opts.from));
  formData.append('to', String(opts.to));
  return request<ImportResult>('/api/v1/products/import', { method: 'POST', formData });
}

/** The photo behind a link: other sites do not let a page read their files, so the server does. */
export async function linkedPhoto(url: string) {
  const blob = await requestBlob('/api/v1/uploads/fetch', { method: 'POST', body: { url } });
  return new File([blob], `photo.${blob.type.split('/')[1]}`, { type: blob.type });
}

export const downloadTemplate = (kind: ItemKind) =>
  download('/api/v1/products/import/template', { kind }, `carthedge-${kind}s.xlsx`);

export const downloadCatalog = (kind: ItemKind) => download('/api/v1/products/export', { kind }, `my-${kind}s.xlsx`);
