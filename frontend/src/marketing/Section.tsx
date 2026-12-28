import type { HTMLAttributes, ReactNode } from 'react';
import { cn } from '@/lib/cn';

/** The page's one vertical beat: 72px between blocks on a phone, 96 on a tablet, 112 on a desktop.
 *  Every marketing section takes it from here, so the gaps cannot drift apart page by page. */
export const rhythm = 'py-9 sm:py-12 lg:py-14';

export function Section({ className, ...rest }: HTMLAttributes<HTMLElement>) {
  return <section className={cn('relative mx-auto w-full max-w-6xl px-5 sm:px-8', rhythm, className)} {...rest} />;
}

/** A section's one message: the heading, and a short line under it when it earns one. */
export function SectionHead({
  title,
  sub,
  align = 'left',
  // the gap to the content below; a caller that needs another one replaces it whole
  className = 'mb-7 sm:mb-9 lg:mb-10',
}: {
  title: string;
  sub?: string;
  align?: 'center' | 'left';
  className?: string;
}) {
  return (
    <Reveal
      className={cn(
        'flex flex-col gap-3 sm:gap-4',
        align === 'center' ? 'items-center text-center' : 'items-start',
        className,
      )}
    >
      <h2 className="max-w-[18ch] text-d2 font-semibold text-hi">{title}</h2>
      {sub && <p className="max-w-[52ch] text-base leading-relaxed text-mid sm:text-lg">{sub}</p>}
    </Reveal>
  );
}

/**
 * Kept as plain wrappers: sections no longer fade in on scroll (a page that
 * assembles itself as you scroll reads as a template). The props stay so
 * every caller keeps working; the hero's one entrance lives in Hero.
 */
export function Reveal({
  children,
  className,
}: {
  children: ReactNode;
  className?: string;
  delay?: number;
  y?: number;
}) {
  return <div className={className}>{children}</div>;
}

export function RevealGroup({
  children,
  className,
}: {
  children: ReactNode;
  className?: string;
  gap?: number;
}) {
  return <div className={className}>{children}</div>;
}

export const revealItem = { hidden: {}, shown: {} };

export function RevealItem({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={className}>{children}</div>;
}
