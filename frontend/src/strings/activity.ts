import type { ActivityChange, ActivityLine, Perm, Role } from '@/api/types';
import { formatPaise } from '@/lib/money';
import { statusName } from '@/ui/Badge';
import { permList, roles } from './team';

type Words = string | ((l: ActivityLine) => string);

const text = (v: unknown) => (typeof v === 'string' || typeof v === 'number' ? String(v) : '');
const count = (n: unknown, one: string, many: string) => `${text(n) || 0} ${n === 1 ? one : many}`;
/** What it was done to, when the server could name it. */
const on = (l: ActivityLine, before: string, otherwise: string) =>
  l.target ? `${before} ${l.target}` : otherwise;
/** "customers, leads and orders" */
const listOf = (names: unknown[]) => names.join(', ').replace(/, ([^,]*)$/, ' and $1');
const channelName = (l: ActivityLine) =>
  ({ whatsapp: 'WhatsApp', instagram: 'Instagram' })[l.target ?? ''] ?? 'a channel';

/** "<name> …": what each line of the activity log says. Names come from backend/internal/server/actions.go. */
const did: Record<string, Words> = {
  'login.ok': 'signed in',
  'login.failed': 'could not sign in: wrong password',
  'login.password': 'changed their password',
  'login.endOthers': 'signed out their other devices',
  'account.export': 'downloaded all the shop data',
  'account.delete': 'closed the shop',
  'account.restore': 'opened the shop again',

  'team.add': (l) => `gave ${l.target} a login`,
  'team.update': (l) => on(l, 'changed the login of', 'changed a login'),
  'team.pause': (l) => `${l.detail.paused === false ? 'reopened' : 'paused'} the login of ${l.target}`,
  'team.link': (l) => on(l, 'made a new login link for', 'made a new login link'),
  'team.password': (l) => on(l, 'set a new password for', 'set a new password for a login'),
  'team.remove': (l) => on(l, 'removed the login of', 'removed a login'),

  'settings.profile': 'changed the shop profile',
  'settings.payments': 'changed where buyers pay',
  'settings.assistant': 'changed the AI assistant',
  'settings.section': (l) =>
    `changed ${
      {
        policies: 'the shop policies',
        ai: 'how the assistant talks',
        checkout: 'the checkout charges',
        gst: 'the GST details',
        alerts: 'the shop alerts',
      }[l.target ?? ''] ?? 'the settings'
    }`,

  'billing.checkout': (l) => on(l, 'opened the payment for the plan', 'opened a plan payment'),
  'billing.topup': 'opened the payment for a pack',
  'billing.paid': 'paid CartHedge',
  'billing.cancel': 'cancelled the CartHedge plan',
  'billing.customRequest': 'asked CartHedge for a custom plan',
  'billing.autopay': 'started setting up autopay',
  'billing.autopayOn': 'turned autopay on',
  'billing.autopayOff': 'turned autopay off',

  'product.create': (l) => on(l, 'added the product', 'added a product'),
  'product.bulk': 'added products in bulk',
  'product.import': 'imported a product file',
  'product.export': 'downloaded the product list',
  'data.export': (l) => `downloaded ${Array.isArray(l.detail.sheets) ? listOf(l.detail.sheets) : 'a list'} in Excel`,
  'product.update': (l) => on(l, 'edited the product', 'edited a product'),
  'product.delete': (l) => on(l, 'deleted the product', 'deleted a product'),
  'product.stock': (l) => on(l, 'changed the stock of', 'changed stock'),
  'product.trending': (l) => on(l, 'changed the trending mark on', 'changed a trending mark'),

  'offer.create': (l) => on(l, 'made the coupon', 'made a coupon'),
  'offer.switch': (l) => `turned the coupon ${l.target ?? ''} ${l.detail.on ? 'on' : 'off'}`,
  'offer.update': (l) => on(l, 'edited the coupon', 'edited a coupon'),
  'offer.delete': (l) => on(l, 'deleted the coupon', 'deleted a coupon'),

  'link.create': (l) => on(l, 'made the link', 'made a link'),
  'link.switch': (l) => `turned the link ${l.target ?? ''} ${l.detail.on ? 'on' : 'off'}`,

  'order.create': (l) => on(l, 'made the order', 'made an order'),
  'order.status': (l) => `moved ${l.target || 'an order'} to ${statusName(text(l.detail.to))}`,
  'order.bulkStatus': (l) =>
    `moved ${count(Array.isArray(l.detail.orders) ? l.detail.orders.length : 0, 'order', 'orders')} to ${statusName(text(l.detail.to))}`,
  'order.ship': (l) => on(l, 'shipped', 'shipped an order'),
  'order.askAgain': (l) => on(l, 'asked the buyer again to confirm', 'asked a buyer again to confirm'),
  'order.address': (l) => on(l, 'changed the address on', 'changed an address'),

  'payment.confirm': (l) =>
    `${l.detail.approved ? 'confirmed the payment' : 'marked the payment as not received'} on ${l.target || 'an order'}`,
  'return.create': (l) =>
    `opened ${l.detail.kind === 'exchange' ? 'an exchange' : 'a return'} on ${l.target || 'an order'}`,
  'return.status': (l) =>
    `moved return ${text(l.detail.return)} on ${l.target || 'an order'} to ${statusName(text(l.detail.to))}`,
  'return.replacement': (l) => on(l, 'sent a replacement for', 'sent a replacement'),
  'refund.create': (l) => on(l, 'recorded a refund on', 'recorded a refund'),
  'refund.process': (l) => on(l, 'marked the refund as paid on', 'marked a refund as paid'),
  'refund.cancel': (l) => on(l, 'cancelled the refund on', 'cancelled a refund'),

  'customer.update': (l) => on(l, 'changed the buyer', 'changed a buyer'),
  'customer.erase': 'erased the personal data of a buyer',
  'customer.stopOffers': (l) => on(l, 'stopped WhatsApp offers to', 'stopped WhatsApp offers to a buyer'),

  'enquiry.create': (l) => on(l, 'added the enquiry of', 'added an enquiry'),
  'enquiry.update': (l) => on(l, 'updated the enquiry of', 'updated an enquiry'),
  'enquiry.delete': (l) => on(l, 'deleted the enquiry of', 'deleted an enquiry'),
  'enquiry.quote': (l) => on(l, 'sent a price to', 'sent a price on an enquiry'),

  'broadcast.terms': 'accepted the broadcast rules',
  'broadcast.create': (l) => on(l, 'wrote the broadcast', 'wrote a broadcast'),
  'broadcast.send': (l) => on(l, 'sent the broadcast', 'sent a broadcast'),
  'broadcast.delete': (l) => on(l, 'deleted the broadcast', 'deleted a broadcast'),

  'invoice.create': (l) => on(l, 'made the invoice for', 'made an invoice'),

  'draft.confirm': 'approved an order draft',
  'draft.discard': 'discarded an order draft',
  'chat.reply': (l) => on(l, 'replied to', 'replied to a buyer'),
  'chat.assistant': (l) => `turned the assistant ${l.detail.on ? 'on' : 'off'} for ${l.target || 'a chat'}`,
  'channel.connect': (l) => `connected ${channelName(l)}`,
  'channel.disconnect': (l) => `disconnected ${channelName(l)}`,
};

/** The sentence after the person's name. An action this app does not know yet still shows, under its own name. */
export function sentence(l: ActivityLine) {
  const words = did[l.action] ?? `did ${l.action}`;
  return typeof words === 'string' ? words : words(l);
}

/** Stored in paise wherever they appear. An offer's value is one too, unless it is a percentage. */
const money = [
  'price',
  'comparePrice',
  'resellerPrice',
  'mrp',
  'shippingFee',
  'freeShippingAbove',
  'codTokenAmount',
  'codMaxOrder',
  'handoffAbove',
  'minAmount',
  'maxDiscount',
];

const fieldNames: Record<string, string> = {
  comparePrice: 'Struck-off price',
  resellerPrice: 'Reseller price',
  stockQty: 'Stock',
  inStock: 'In stock',
  sku: 'SKU',
  mrp: 'MRP',
  hsn: 'HSN',
  gstRate: 'GST rate',
  images: 'Photos',
  kind: 'Type',
  ask: 'Ask buyers',
  originCountry: 'Made in',
  logoUrl: 'Logo',
  sells: 'Sells',
  codEnabled: 'COD',
  codTokenAmount: 'COD token',
  codMaxOrder: 'COD up to',
  shippingFee: 'Shipping fee',
  freeShippingAbove: 'Free shipping above',
  baselineRtoPercent: 'Past RTO %',
  upiId: 'UPI ID',
  razorpayKeyId: 'Razorpay key',
  whatsapp: 'WhatsApp',
  gstin: 'GSTIN',
  aiAutoReply: 'Answers buyers by itself',
  aiAutoOrder: 'Makes orders by itself',
  aiNotes: 'Notes for the assistant',
  faqs: 'Questions and answers',
  codFee: 'COD fee',
  recovery: 'Dropped order reminder',
  defaultHsn: 'Usual HSN',
  defaultRate: 'Usual GST rate',
  push: 'Device alerts',
  handoffAbove: 'Hands over above',
  replyWhen: 'Replies',
  productIds: 'Products it works on',
  expiresAt: 'Ends on',
  maxUses: 'Total uses',
  maxPerCustomer: 'Uses per buyer',
  firstOrderOnly: 'First order only',
  hidePhones: 'Buyer numbers hidden',
};
const fieldName = (f: string) => {
  const words = fieldNames[f] ?? f.replace(/([A-Z])/g, ' $1').toLowerCase();
  return words.charAt(0).toUpperCase() + words.slice(1);
};

// longer than this is a text, not a value: "Description changed" says enough
const valueMax = 60;

function value(field: string, v: unknown): string {
  if (v === null || v === undefined || v === '') return 'nothing';
  if (typeof v === 'boolean') return v ? 'yes' : 'no';
  if (typeof v === 'number') return money.includes(field) ? formatPaise(v) : String(v);
  if (field === 'role') return roles[v as Role]?.label ?? String(v);
  return String(v);
}

function change({ field, from, to }: ActivityChange, l: ActivityLine) {
  const name = fieldName(field);
  const long = [from, to].some((v) => typeof v === 'string' && v.length > valueMax);
  // lists are kept as their length: the same length means something inside moved
  if (long || from === to || field === 'logoUrl') return `${name} changed`;
  if (field === 'value' && l.action === 'offer.update') return `${name} changed`;
  return `${name}: ${value(field, from)} to ${value(field, to)}`;
}

/** The facts under the sentence: amounts, references, and each field before and after. */
export function facts(l: ActivityLine): string[] {
  const d = l.detail;
  const out: string[] = [];
  const add = (label: string, v: unknown) => text(v) && out.push(label ? `${label} ${text(v)}` : text(v));
  if (typeof d.amount === 'number' && d.amount > 0) out.push(formatPaise(d.amount));
  if (l.action.startsWith('refund.'))
    add(
      'by',
      { upi: 'UPI', razorpay: 'Razorpay', cash: 'cash', bank: 'bank transfer' }[text(d.method)] ?? d.method,
    );
  add('reference', d.reference);
  add('', d.courier);
  add('tracking', d.tracking);
  add('new order', d.replacement);
  add('invoice', d.number);
  if (l.action === 'order.status' && d.from) out.push(`was ${statusName(text(d.from))}`);
  if (l.action === 'order.bulkStatus' && Array.isArray(d.orders)) out.push(d.orders.join(', '));
  if (l.action === 'enquiry.update' && d.to) out.push(`now ${statusName(text(d.to))}`);
  if (l.action === 'customer.update') {
    add('group', d.segment);
    if (typeof d.risk === 'boolean') out.push(d.risk ? 'marked as risky' : 'risk mark removed');
  }
  if (l.action.startsWith('team.') && d.role) {
    out.push(roles[d.role as Role]?.label ?? text(d.role));
    if (Array.isArray(d.perms) && d.role === 'custom') out.push(permList(d.perms as Perm[]));
    if (d.passwordSet) out.push('set the password too');
  }
  if (Array.isArray(d.gained)) out.push(`can now open ${permList(d.gained as Perm[])}`);
  if (Array.isArray(d.lost)) out.push(`can no longer open ${permList(d.lost as Perm[])}`);
  if (l.action === 'product.bulk' || l.action === 'product.import') {
    if (d.created) out.push(`${text(d.created)} added`);
    if (d.updated) out.push(`${text(d.updated)} changed`);
  }
  if (l.action === 'channel.connect') add('', d.account);
  for (const c of d.changes ?? []) out.push(change(c, l));
  if (d.newSecret) out.push('Razorpay secret replaced');
  return out.map((f) => f.charAt(0).toUpperCase() + f.slice(1));
}

export const kinds = [
  { value: '', label: 'Everything' },
  { value: 'orders', label: 'Orders and links' },
  { value: 'money', label: 'Payments and refunds' },
  { value: 'catalog', label: 'Products and offers' },
  { value: 'buyers', label: 'Buyers and chats' },
  { value: 'settings', label: 'Settings' },
  { value: 'team', label: 'Logins and team' },
];
