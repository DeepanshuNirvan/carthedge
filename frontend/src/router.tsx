import { lazy, Suspense, type ReactNode } from 'react';
import { createBrowserRouter } from 'react-router-dom';
import { Toaster } from './ui/Toaster';
import { ErrorBoundary } from './ErrorBoundary';
import { PageLoader } from './ui/PageLoader';
import solutions from './strings/solutions.json';

// each surface is its own lazy bundle — three.js never reaches app/store chunks
const MarketingHome = lazy(() => import('./marketing/pages/HomePage'));
const ContactPage = lazy(() => import('./marketing/pages/ContactPage'));
const ServicesPage = lazy(() => import('./marketing/pages/ServicesPage'));
const SolutionPage = lazy(() => import('./marketing/pages/SolutionPage'));
const LegalPage = lazy(() => import('./marketing/pages/LegalPage'));
const AppRoot = lazy(() => import('./app/AppRoot'));
const AdminRoot = lazy(() => import('./admin/AdminRoot'));
const ResetPasswordPage = lazy(() => import('./app/auth/ResetPasswordPage'));
const JoinPage = lazy(() => import('./app/auth/JoinPage'));
const StorePage = lazy(() => import('./store-front/storefront/StorePage'));
const ProductPage = lazy(() => import('./store-front/product/ProductPage'));
const StorePoliciesPage = lazy(() => import('./store-front/policies/StorePoliciesPage'));
const LinkCheckoutPage = lazy(() => import('./store-front/checkout/LinkCheckoutPage'));
const TrackPage = lazy(() => import('./store-front/tracking/TrackPage'));
const CodConfirmPage = lazy(() => import('./store-front/tracking/CodConfirmPage'));
const UnsubscribePage = lazy(() => import('./store-front/UnsubscribePage'));
const NotFound = lazy(() => import('./NotFound'));

const wrap = (node: ReactNode) => (
  <ErrorBoundary>
    <Suspense fallback={<PageLoader />}>{node}</Suspense>
    <Toaster />
  </ErrorBoundary>
);

export const router = createBrowserRouter([
  { path: '/', element: wrap(<MarketingHome />) },
  { path: '/contact', element: wrap(<ContactPage />) },
  { path: '/services', element: wrap(<ServicesPage />) },
  // one page per search phrase; the server's knownRoute reads the same file
  ...solutions.pages.map((p) => ({ path: `/${p.slug}`, element: wrap(<SolutionPage slug={p.slug} />) })),
  // linked from the footer, and required before Meta will publish the app
  { path: '/privacy', element: wrap(<LegalPage doc="privacy" />) },
  { path: '/terms', element: wrap(<LegalPage doc="terms" />) },
  { path: '/data-deletion', element: wrap(<LegalPage doc="dataDeletion" />) },
  // the forgot-password email links here, outside the /app guard
  { path: '/reset-password', element: wrap(<ResetPasswordPage />) },
  // the link an owner shares with a new helper
  { path: '/join', element: wrap(<JoinPage />) },
  { path: '/app/*', element: wrap(<AppRoot />) },
  { path: '/admin/*', element: wrap(<AdminRoot />) },
  { path: '/s/:businessCode', element: wrap(<StorePage />) },
  { path: '/s/:businessCode/p/:productId', element: wrap(<ProductPage />) },
  { path: '/s/:businessCode/policies', element: wrap(<StorePoliciesPage />) },
  { path: '/l/:businessCode/:token', element: wrap(<LinkCheckoutPage />) },
  { path: '/track', element: wrap(<TrackPage />) },
  { path: '/o/:orderCode', element: wrap(<TrackPage />) },
  { path: '/o/:orderCode/confirm', element: wrap(<CodConfirmPage />) },
  // the stop link at the foot of every WhatsApp broadcast
  { path: '/unsubscribe/:token', element: wrap(<UnsubscribePage />) },
  { path: '*', element: wrap(<NotFound />) },
]);
