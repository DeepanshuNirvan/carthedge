import type { HTMLAttributes, ReactNode } from 'react';
import { cn } from '@/lib/cn';

export function Section({ className, ...rest }: HTMLAttributes<HTMLElement>) {
  return (
    <section
      className={cn('relative mx-auto w-full max-w-6xl px-5 py-12 sm:px-8 sm:py-20', className)}
      {...rest}
    />
  );
}

/** A section's one message: the heading, and a short line under it when it earns one. */
export function SectionHead({
  title,
  sub,
  align = 'left',
  className,
}: {
  title: string;
  sub?: string;
  align?: 'center' | 'left';
  className?: string;
}) {
  return (
    <Reveal
      className={cn(
        'mb-10 flex flex-col gap-4 sm:mb-14',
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
