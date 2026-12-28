import { useEffect, useLayoutEffect } from 'react';
import { useLocation, useNavigationType } from 'react-router-dom';

/**
 * Scrolling on the marketing pages is the browser's own: it runs off the main
 * thread, so it stays smooth while the page is busy. This only decides where a
 * page opens (at the section a link names, else the top; back and forward keep
 * the reader's place) and lets on-page links glide instead of jump.
 */
export function useMarketingScroll() {
  const { pathname, hash } = useLocation();
  const arrivedBy = useNavigationType();

  useEffect(() => {
    // on for the click only: left on, it also animates the browser's own jump back to the
    // reader's place on Back, and anything that moves meanwhile stops that halfway
    const root = document.documentElement.classList;
    let timer = 0;
    const settle = () => root.remove('motion-safe:scroll-smooth');
    const glide = (e: MouseEvent) => {
      if (!(e.target as Element).closest('a[href^="#"]')) return;
      root.add('motion-safe:scroll-smooth');
      clearTimeout(timer);
      timer = window.setTimeout(settle, 200);
    };
    document.addEventListener('click', glide, true);
    return () => {
      document.removeEventListener('click', glide, true);
      clearTimeout(timer);
      settle();
    };
  }, []);

  useLayoutEffect(() => {
    // by id, not as a selector: "#_=_" (Facebook adds it) is no valid selector and would throw
    const section = document.getElementById(hash.slice(1));
    if (section) section.scrollIntoView({ behavior: 'instant' });
    else if (arrivedBy !== 'POP') window.scrollTo({ top: 0, behavior: 'instant' });
    // a hash that changes on the same page is an on-page link: the browser scrolls that one
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pathname]);
}
