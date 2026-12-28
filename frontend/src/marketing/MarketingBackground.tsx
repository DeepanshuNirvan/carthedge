/**
 * The lane at night (or by day): warm light falling from the strand overhead and
 * one stall lamp off the right edge. Painted once and never moved: a full-screen
 * light that changes with scroll redraws the whole window on every frame, and
 * everything blurred above it with it. As tall as the phone screen gets, so a
 * collapsing address bar does not repaint it either.
 */
export function MarketingBackground() {
  return <div aria-hidden className="marketing-light pointer-events-none fixed inset-x-0 top-0 -z-10 h-lvh" />;
}
