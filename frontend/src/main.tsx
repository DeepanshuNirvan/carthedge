import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { HelmetProvider } from 'react-helmet-async';
import { RouterProvider } from 'react-router-dom';
import { ThemeProvider } from './theme/ThemeProvider';
import { router } from './router';
import { ApiError } from './api/http';
import { loginOf, useAuth } from './store/auth';
import { initAnalytics } from './lib/analytics';
import { ConsentBanner } from './ui/ConsentBanner';
import './theme/fonts.css';
import './theme/tokens.css';
import './theme/glass.css';
import './index.css';

const queryClient = new QueryClient({
  defaultOptions: {
    // without a signal, fail and say so: by default a request made offline waits
    // unseen, so lists look empty and buttons spin until the signal is back
    mutations: { networkMode: 'always' },
    queries: {
      networkMode: 'always',
      refetchOnReconnect: true,
      staleTime: 30_000,
      retry: (failureCount, error) => {
        if (error instanceof ApiError && error.status > 0 && error.status < 500) return false;
        return failureCount < 2;
      },
    },
  },
});

// what one login loaded is not for the next: a helper signing in on the owner's
// computer must not find the owner's figures still on it, nor keep what a
// switched-off page had loaded
useAuth.subscribe((now, was) => {
  if (loginOf(now) === loginOf(was)) return;
  if (now.refreshToken) void queryClient.resetQueries();
  else queryClient.clear();
});

// a tab left open while a new version goes out asks for a script that is gone:
// load the new version, once, and never when the signal is what failed
window.addEventListener('vite:preloadError', () => {
  const last = Number(sessionStorage.getItem('carthedge-reloaded'));
  if (!navigator.onLine || Date.now() - last < 60_000) return;
  sessionStorage.setItem('carthedge-reloaded', String(Date.now()));
  location.reload();
});

const subscribe = router.subscribe.bind(router);
initAnalytics(subscribe);

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <HelmetProvider>
      <QueryClientProvider client={queryClient}>
        <ThemeProvider>
          <RouterProvider router={router} />
          <ConsentBanner subscribe={subscribe} />
        </ThemeProvider>
      </QueryClientProvider>
    </HelmetProvider>
  </StrictMode>,
);
