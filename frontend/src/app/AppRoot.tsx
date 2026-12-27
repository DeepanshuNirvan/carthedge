import type { ReactNode } from 'react';
import { Navigate, Route, Routes, useLocation } from 'react-router-dom';
import { useAuth } from '@/store/auth';
import { activeSupport, useSupport } from '@/store/support';
import type { SupportSession } from '@/api/types';
import { Seo } from '@/lib/seo';
import LoginPage from './auth/LoginPage';
import RegisterPage from './auth/RegisterPage';
import { AppShell } from './shell/AppShell';
import { FeatureGate } from './shell/FeatureGate';
import { Allowed } from './shell/Allowed';
import { pageNeeds, type Page } from './shell/nav';
import DashboardPage from './dashboard/DashboardPage';
import OrdersPage from './orders/OrdersPage';
import ProductsPage from './products/ProductsPage';
import LinksPage from './links/LinksPage';
import CustomersPage from './customers/CustomersPage';
import EnquiriesPage from './enquiries/EnquiriesPage';
import AiDeskPage from './aiDesk/AiDeskPage';
import InsightsPage from './insights/InsightsPage';
import BroadcastsPage from './broadcasts/BroadcastsPage';
import InvoicesPage from './invoices/InvoicesPage';
import AnalyticsPage from './analytics/AnalyticsPage';
import SettingsPage from './settings/SettingsPage';
import BillingPage from './billing/BillingPage';
import TeamPage from './team/TeamPage';
import PrintSlips from './print/PrintSlips';

// An admin's "view as seller" opens /app#support=<session>: take it into this
// tab's support store and drop it from the address bar before anything renders.
(function takeSupportSession() {
  const m = window.location.hash.match(/^#support=(.+)$/);
  if (!m) return;
  try {
    const bin = atob(m[1].replace(/-/g, '+').replace(/_/g, '/'));
    const json = new TextDecoder().decode(Uint8Array.from(bin, (c) => c.charCodeAt(0)));
    useSupport.getState().start(JSON.parse(json) as SupportSession);
  } catch {
    // a mangled link just opens the normal app
  }
  window.history.replaceState(null, '', window.location.pathname + window.location.search);
})();

function RequireAuth({ children }: { children: ReactNode }) {
  const authed = useAuth((s) => !!s.refreshToken);
  useSupport((s) => s.session); // re-render when a support view starts or ends
  // signed out on the way to an order (an alert's link) or to paying for a plan: log in, then on to it
  const from = useLocation();
  const buy = new URLSearchParams(from.search).get('buy');
  if (!authed && !activeSupport())
    return <Navigate to={buy ? `/app/login?plan=${encodeURIComponent(buy)}` : '/app/login'} state={{ from }} replace />;
  return <>{children}</>;
}

/** A page of the workspace, for logins that may open it. */
const guard = (page: Page, node: ReactNode) => <Allowed need={pageNeeds[page]}>{node}</Allowed>;

export default function AppRoot() {
  return (
    <>
      <Seo title="CartHedge Seller" description="CartHedge seller workspace." path="/app" noIndex />
      <Routes>
        <Route path="login" element={<LoginPage />} />
        <Route path="register" element={<RegisterPage />} />
        <Route
          path="print/slips"
          element={
            <RequireAuth>
              <Allowed need={['orders']}>
                <PrintSlips />
              </Allowed>
            </RequireAuth>
          }
        />
        <Route
          element={
            <RequireAuth>
              <AppShell />
            </RequireAuth>
          }
        >
          <Route index element={<DashboardPage />} />
          <Route path="orders" element={guard('orders', <OrdersPage />)} />
          <Route path="products" element={guard('products', <ProductsPage />)} />
          <Route path="links" element={guard('links', <LinksPage />)} />
          <Route path="customers" element={guard('customers', <CustomersPage />)} />
          <Route path="enquiries" element={guard('enquiries', <EnquiriesPage />)} />
          <Route
            path="ai"
            element={guard(
              'ai',
              <FeatureGate capability="ai">
                <AiDeskPage />
              </FeatureGate>,
            )}
          />
          <Route path="insights" element={guard('insights', <InsightsPage />)} />
          <Route
            path="broadcasts"
            element={guard(
              'broadcasts',
              <FeatureGate capability="broadcasts">
                <BroadcastsPage />
              </FeatureGate>,
            )}
          />
          <Route
            path="invoices"
            element={guard(
              'invoices',
              <FeatureGate capability="invoices">
                <InvoicesPage />
              </FeatureGate>,
            )}
          />
          <Route path="analytics" element={guard('analytics', <AnalyticsPage />)} />
          <Route path="settings" element={<SettingsPage />} />
          <Route path="billing" element={guard('billing', <BillingPage />)} />
          <Route path="team" element={guard('team', <TeamPage />)} />
          <Route path="*" element={<Navigate to="/app" replace />} />
        </Route>
      </Routes>
    </>
  );
}
