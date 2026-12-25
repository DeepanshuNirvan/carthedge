import { useEffect } from 'react';

// Overlays close in any order (a question inside a sheet outlives it for a
// moment), so they are counted: the last one out frees the page.
let overlays = 0;

/** Freeze the page behind any overlay — sheets, modals, mobile nav drawers. */
export function useScrollLock(locked: boolean) {
  useEffect(() => {
    if (!locked) return;
    overlays++;
    document.body.style.overflow = 'hidden';
    return () => {
      overlays--;
      if (!overlays) document.body.style.overflow = '';
    };
  }, [locked]);
}
