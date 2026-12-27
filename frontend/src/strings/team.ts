import type { Member, Perm, Role } from '@/api/types';

/** What each role is called and what it is for: one source for the team page, the invite and the activity log. */
export const roles: Record<Role, { label: string; blurb: string }> = {
  owner: { label: 'Owner', blurb: 'Everything' },
  admin: { label: 'Admin', blurb: 'Everything, except your payment account, your full data download and closing the shop' },
  manager: { label: 'Manager', blurb: 'Runs orders, products and chats. No sales figures and no payments' },
  packer: { label: 'Packing', blurb: 'Orders and shipping only' },
  chat: { label: 'Chat helper', blurb: 'Answers buyers and takes their orders' },
  accountant: { label: 'CA', blurb: 'Reads invoices and sales. Cannot change anything' },
  custom: { label: 'Custom', blurb: 'Tick exactly what they can open' },
};

export const roleOrder: Member['role'][] = ['packer', 'chat', 'manager', 'admin', 'accountant', 'custom'];

/** The ticks a role comes with; mirrors team.roles in Go, which decides. */
export const rolePerms: Record<Member['role'], Perm[]> = {
  admin: ['orders', 'payments', 'catalog', 'chats', 'customers', 'sales', 'invoices', 'offers'],
  manager: ['orders', 'catalog', 'chats', 'customers', 'invoices', 'offers'],
  packer: ['orders'],
  chat: ['orders', 'chats', 'customers'],
  accountant: ['sales', 'invoices'],
  custom: [],
};

export const permInfo: Record<Perm, { label: string; blurb: string }> = {
  orders: { label: 'Orders', blurb: 'Create, pack and ship orders, handle returns' },
  payments: { label: 'Payments', blurb: 'Confirm UPI payments and give refunds' },
  catalog: { label: 'Products', blurb: 'Add and edit products, prices and stock' },
  chats: { label: 'Chats', blurb: 'Read and answer buyers, approve AI order drafts, enquiries' },
  customers: { label: 'Customers', blurb: 'The buyer list with past orders' },
  sales: { label: 'Sales and earnings', blurb: 'Revenue, reports and best sellers' },
  invoices: { label: 'Invoices', blurb: 'Create and download invoices' },
  offers: { label: 'Offers', blurb: 'Coupon codes and WhatsApp broadcasts' },
};

export const permList = (perms: Perm[]) => perms.map((p) => permInfo[p]?.label ?? p).join(', ');
