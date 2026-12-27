import {
  BarChart3,
  Bot,
  ClipboardList,
  FileText,
  KanbanSquare,
  KeyRound,
  LayoutDashboard,
  Lightbulb,
  Link2,
  Package,
  Podcast,
  Settings,
  Users,
  UsersRound,
  Wallet,
} from 'lucide-react';
import { useBusiness } from '@/api/business';
import { useAccess, type Access } from '@/api/team';
import type { Capability, Perm, Sells } from '@/api/types';
import { catalogWords } from '@/lib/catalog';

/** What each page needs: any one of these switches, or the owner and admins. The menu and the routes share it. */
export const pageNeeds = {
  orders: ['orders', 'payments'],
  enquiries: ['chats'],
  products: ['catalog'],
  links: ['orders', 'chats', 'catalog'],
  customers: ['customers'],
  ai: ['chats'],
  insights: ['sales'],
  broadcasts: ['offers'],
  invoices: ['invoices'],
  analytics: ['sales'],
  billing: 'admin',
  team: 'admin',
} satisfies Record<string, Perm[] | 'admin'>;
export type Page = keyof typeof pageNeeds;

export const mayOpen = ({ admin, can }: Access, need: Perm[] | 'admin') =>
  need === 'admin' ? admin : can(...need);

export type NavItem = {
  to: string;
  label: string;
  icon: typeof LayoutDashboard;
  end?: boolean;
  cap?: Capability;
  page?: Page;
};

const orders: NavItem = { to: '/app/orders', label: 'Orders', icon: KanbanSquare, page: 'orders' };
const enquiries: NavItem = {
  to: '/app/enquiries',
  label: 'Enquiries',
  icon: ClipboardList,
  page: 'enquiries',
};

/**
 * The workspace menu, worded for what the business sells and cut to what this
 * login may open. A services business gets Enquiries where Orders was (orders
 * still exist for custom payment links, lower down), and one that sells both
 * gets both.
 */
function navFor(sells: Sells | undefined, access: Access) {
  const catalog: NavItem = {
    to: '/app/products',
    label: catalogWords(sells).title,
    icon: Package,
    page: 'products',
  };
  const work =
    sells === 'services'
      ? [enquiries, catalog, orders]
      : sells === 'both'
        ? [orders, enquiries, catalog]
        : [orders, catalog];
  const all: { title: string; items: NavItem[] }[] = [
    {
      title: 'Sell',
      items: [
        { to: '/app', label: 'Dashboard', icon: LayoutDashboard, end: true },
        ...work,
        { to: '/app/links', label: 'Links', icon: Link2, page: 'links' },
        { to: '/app/customers', label: 'Customers', icon: Users, page: 'customers' },
      ],
    },
    {
      title: 'Assistant',
      items: [
        { to: '/app/ai', label: 'AI Desk', icon: Bot, cap: 'ai', page: 'ai' },
        { to: '/app/insights', label: 'Insights', icon: Lightbulb, page: 'insights' },
        { to: '/app/broadcasts', label: 'Broadcasts', icon: Podcast, cap: 'broadcasts', page: 'broadcasts' },
      ],
    },
    {
      title: 'Money',
      items: [
        { to: '/app/invoices', label: 'Invoices', icon: FileText, cap: 'invoices', page: 'invoices' },
        { to: '/app/analytics', label: 'Analytics', icon: BarChart3, page: 'analytics' },
        { to: '/app/billing', label: 'Billing', icon: Wallet, page: 'billing' },
      ],
    },
    {
      title: access.admin ? 'Shop' : 'You',
      items: [
        { to: '/app/team', label: 'Team', icon: UsersRound, page: 'team' },
        access.admin
          ? { to: '/app/settings', label: 'Settings', icon: Settings }
          : { to: '/app/settings', label: 'My login', icon: KeyRound },
      ],
    },
  ];
  const groups = all
    .map((g) => ({ ...g, items: g.items.filter((i) => !i.page || mayOpen(access, pageNeeds[i.page])) }))
    .filter((g) => g.items.length > 0);
  const navItems = groups.flatMap((g) => g.items);
  // the four daily destinations get a native-style tab bar; the rest live behind "More".
  // Only a services-only business swaps Orders for Enquiries: a product seller
  // who adds a first service (which makes them "both") keeps the bar they know.
  const daily = ['/app', sells === 'services' ? '/app/enquiries' : '/app/orders', '/app/products', '/app/ai'];
  const first = navItems.filter((i) => daily.includes(i.to));
  // a helper without one of them gets their next page in its place
  const fill = navItems.filter((i) => !first.includes(i)).slice(0, daily.length - first.length);
  const tabItems = navItems.filter((i) => first.includes(i) || fill.includes(i));
  return { groups, tabItems, moreItems: navItems.filter((i) => !tabItems.includes(i)) };
}

/** The menu for the signed-in person; the product menu until the business has loaded. */
export function useNav() {
  const { data: business } = useBusiness();
  return navFor(business?.sells, useAccess());
}
