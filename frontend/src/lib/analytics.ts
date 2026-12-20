// Ad measurement for CartHedge's own pages: Meta Pixel + Google tag (GA4 or Google Ads).
// Nothing loads until the visitor says yes, and never on a seller's buyer-facing pages
// (storefront, link checkout, tracking): those visitors are the seller's customers, not ours.
// IDs are baked at build time; with neither set, the whole module is inert.

const PIXEL_ID = import.meta.env.VITE_META_PIXEL_ID || '';
const GTAG_ID = import.meta.env.VITE_GTAG_ID || '';
const KEY = 'carthedge-consent';

type Consent = 'granted' | 'denied';
type Fbq = ((...args: unknown[]) => void) & {
  queue?: unknown[];
  loaded?: boolean;
  version?: string;
  push?: unknown;
  callMethod?: (...args: unknown[]) => void;
  disablePushState?: boolean;
};

declare global {
  interface Window {
    fbq?: Fbq;
    _fbq?: Fbq;
    dataLayer?: unknown[];
    gtag?: (...args: unknown[]) => void;
  }
}

export const trackingConfigured = Boolean(PIXEL_ID || GTAG_ID);

const NOT_OURS = /^\/(s|l|o|track|unsubscribe|admin)(\/|$)/;
export const isOwnPage = (path: string) => !NOT_OURS.test(path);

export function getConsent(): Consent | null {
  try {
    const v = localStorage.getItem(KEY);
    return v === 'granted' || v === 'denied' ? v : null;
  } catch {
    return null;
  }
}

let loaded = false;

function loadScript(src: string) {
  const s = document.createElement('script');
  s.async = true;
  s.src = src;
  document.head.appendChild(s);
}

function load() {
  if (loaded || !trackingConfigured || getConsent() !== 'granted' || !isOwnPage(location.pathname)) return;
  loaded = true;
  if (PIXEL_ID) {
    // Meta's standard stub: queue calls until fbevents.js arrives and sets callMethod
    const q: Fbq = function (...args: unknown[]) {
      if (q.callMethod) q.callMethod.call(q, ...args);
      else q.queue!.push(args);
    };
    q.push = q;
    q.loaded = true;
    q.version = '2.0';
    q.queue = [];
    // we send page views ourselves (skipping buyer pages), so no history auto-tracking
    // and no automatic click/form events
    q.disablePushState = true;
    window.fbq = window._fbq = q;
    loadScript('https://connect.facebook.net/en_US/fbevents.js');
    window.fbq('set', 'autoConfig', false, PIXEL_ID);
    window.fbq('init', PIXEL_ID);
  }
  if (GTAG_ID) {
    window.dataLayer = window.dataLayer || [];
    window.gtag = function () {
      // gtag.js reads the arguments object itself, not an array
      // eslint-disable-next-line prefer-rest-params
      window.dataLayer!.push(arguments);
    };
    loadScript(`https://www.googletagmanager.com/gtag/js?id=${encodeURIComponent(GTAG_ID)}`);
    window.gtag('js', new Date());
    window.gtag('config', GTAG_ID, { send_page_view: false });
  }
  pageView(location.pathname);
}

export function setConsent(v: Consent) {
  try {
    localStorage.setItem(KEY, v);
  } catch {
    /* private mode: the choice lasts this visit */
  }
  if (v === 'granted') load();
}

export function pageView(path: string) {
  if (!loaded || !isOwnPage(path)) return;
  window.fbq?.('track', 'PageView');
  window.gtag?.('event', 'page_view', { page_path: path, page_location: location.href });
}

// The funnel events ads optimise for. Names are each platform's standard ones.
export function trackLead() {
  if (!loaded) return;
  window.fbq?.('track', 'Lead');
  window.gtag?.('event', 'generate_lead');
}

export function trackSignup() {
  if (!loaded) return;
  window.fbq?.('track', 'CompleteRegistration');
  window.fbq?.('track', 'StartTrial', { value: 0, currency: 'INR' });
  window.gtag?.('event', 'sign_up', { method: 'phone' });
}

// Called once at startup with the router, so SPA navigations count as page views.
export function initAnalytics(subscribe: (fn: (s: { location: { pathname: string } }) => void) => void) {
  load();
  let last = location.pathname;
  subscribe((s) => {
    const p = s.location.pathname;
    if (p === last) return;
    last = p;
    load();
    pageView(p);
  });
}
