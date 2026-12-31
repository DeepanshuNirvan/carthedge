import { download } from './http';

export type ExportSheet = 'customers' | 'leads' | 'orders';

/** The chosen lists as one Excel file, a sheet each. Filters are the ones the list screens send. */
export const downloadSheets = (sheets: ExportSheet[], filters: Record<string, string | undefined>) =>
  download('/api/v1/export', { sheets: sheets.join(','), ...filters }, `carthedge-${sheets.join('-')}.xlsx`);
