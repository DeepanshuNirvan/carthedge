import { useRef, useState } from 'react';
import { motion, useMotionValueEvent, useReducedMotion, useScroll, useSpring, useTransform } from 'framer-motion';
import { Instagram, Link2, MessageCircle, Phone, Store } from 'lucide-react';
import { journey } from '@/strings/marketing';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import { cn } from '@/lib/cn';
import { StatusChip } from '@/ui/Badge';
import { MoneyText } from '@/ui/MoneyText';
import { BulbString } from '@/ui/BulbString';
import { Reveal, Section, SectionHead } from '../Section';

const cols = journey.columns;
const c = journey.card;
const sourceIcon = { instagram: Instagram, whatsapp: MessageCircle, link: Link2, store: Store, phone: Phone } as const;

/** An order already resting in a lane: quiet, so the one being followed stays the subject. */
function RestingOrder({ buyer, source, total }: (typeof journey.others)[number]) {
  const Icon = sourceIcon[source as keyof typeof sourceIcon];
  return (
    <div className="flex items-center gap-2 rounded-md bg-surface/60 px-2.5 py-2 opacity-70 hairline">
      <Icon className="size-3.5 shrink-0 text-low max-lg:hidden" aria-hidden />
      <span className="min-w-0 flex-1 truncate text-note font-medium text-mid">{buyer}</span>
      <MoneyText paise={total} className="text-caption text-low" />
    </div>
  );
}

/** In a lane narrower than on a wide desktop, the card drops what would not fit. */
function OrderCard({ status, lane, className }: { status: string; lane?: boolean; className?: string }) {
  return (
    <div className={cn('panel rounded-lg p-3.5 shadow-float', className)}>
      <div className="flex items-center justify-between gap-2">
        <span className="flex items-center gap-1.5 text-caption font-medium text-low">
          <Instagram className="size-3.5" aria-hidden /> {c.source}
        </span>
        <span className={cn('font-mono text-caption text-low', lane && 'max-xl:hidden')}>#{c.code}</span>
      </div>
      <p className="mt-2.5 text-copy font-semibold tracking-snug text-hi">{c.buyer}</p>
      <p className={cn('mt-0.5 truncate text-note text-mid', lane && 'max-lg:hidden')}>{c.item}</p>
      <div className={cn('mt-3 flex items-center justify-between gap-2', lane && 'max-lg:flex-col max-lg:items-start')}>
        <StatusChip status={status} />
        <MoneyText paise={c.total} className="text-ui font-semibold text-hi" />
      </div>
    </div>
  );
}

/** Stacked journey for phones, short screens and reduced motion: the same story as a vertical strand. */
function JourneyList() {
  return (
    <ol className="relative flex flex-col gap-6 pl-8">
      <span aria-hidden className="absolute bottom-3 left-[5px] top-3 w-px bg-wire/15" />
      {cols.map((col, i) => (
        <Reveal key={col.status} delay={i * 0.04}>
          <li className="relative">
            <span className="bulb absolute -left-8 top-1 size-3" data-state="done" />
            <div className="flex items-center gap-2">
              <StatusChip status={col.status} />
            </div>
            <p className="mt-2 text-sm leading-relaxed text-mid">{col.note}</p>
          </li>
        </Reveal>
      ))}
    </ol>
  );
}

export function OrderJourney() {
  const reducedMotion = useReducedMotion();
  // the pinned board needs 600px of height: a phone on its side is wide enough for it but far too short
  const small = useMediaQuery('(max-width: 767px), (max-height: 599px)');
  return (
    <Section id="journey">
      {reducedMotion || small ? (
        <>
          <SectionHead title={journey.title} sub={journey.sub} />
          <OrderCard status="delivered" className="mb-8 max-w-sm" />
          <JourneyList />
        </>
      ) : (
        <PinnedBoard />
      )}
    </Section>
  );
}

/**
 * The board holds still in the middle of the screen while the empty run below it scrolls
 * by, and the order moves one lane at a time. Only the board's own height is pinned, not
 * a whole screen, so the sections before and after it sit at the page's usual distance.
 */
function PinnedBoard() {
  const run = useRef<HTMLDivElement>(null);
  // the run starts where the board ends: about four fifths down the screen while it is held
  const { scrollYProgress } = useScroll({ target: run, offset: ['start 0.82', 'end 0.82'] });
  // hold at each column, travel between them
  const col = useTransform(
    scrollYProgress,
    [0, 0.1, 0.2, 0.32, 0.42, 0.54, 0.64, 0.76, 0.86, 1],
    [0, 0, 1, 1, 2, 2, 3, 3, 4, 4],
  );
  const smooth = useSpring(col, { stiffness: 160, damping: 28, mass: 0.6 });
  const x = useTransform(smooth, (v) => `calc(${v} * (100% + 0.75rem))`);
  const [idx, setIdx] = useState(0);
  useMotionValueEvent(col, 'change', (v) => setIdx(Math.round(v)));

  return (
    <div>
      <div className="sticky top-[max(5.5rem,calc(50dvh-19rem))]">
        <SectionHead title={journey.title} sub={journey.sub} className="mb-8" />

        <div className="grid grid-cols-5 gap-3">
          {cols.map((column, i) => (
            <div key={column.status} className="flex items-center gap-2 px-1">
              <span className="bulb size-2.5" data-lit={i === idx} data-state={i < idx ? 'done' : undefined} />
              <span className={cn('text-ui font-semibold transition-colors duration-std', i <= idx ? 'text-hi' : 'text-low')}>
                {column.label}
              </span>
            </div>
          ))}
        </div>

        {/* lanes, with the one order riding across them */}
        <div className="relative mt-3">
          <div className="grid grid-cols-5 gap-3">
            {cols.map((column, i) => (
              <div
                key={column.status}
                className={cn(
                  'relative flex h-[clamp(13.5rem,32dvh,20rem)] flex-col justify-end gap-2 rounded-lg p-2.5 transition-[background-color,box-shadow] duration-expr',
                  i === idx
                    ? 'bg-bulb/7 ring-1 ring-inset ring-bulb/28'
                    : 'bg-field/4 hairline',
                )}
              >
                <RestingOrder {...journey.others[i]} />
                {/* the lane's lamps: lit while the followed order stands in it */}
                <span className="flex justify-center pb-1">
                  <BulbString count={5} lit={i === idx ? 2 : -1} />
                </span>
              </div>
            ))}
          </div>
          <motion.div style={{ x }} className="absolute left-0 top-3 w-[calc((100%-3rem)/5)] px-2.5 will-change-transform">
            <OrderCard lane status={cols[idx].status} />
          </motion.div>
        </div>

        <div className="mt-4 grid grid-cols-5 gap-3">
          {cols.map((column, i) => (
            <p
              key={column.status}
              className={cn(
                'px-1 text-note leading-snug transition-[color,opacity] duration-std',
                i === idx ? 'text-hi' : i < idx ? 'text-mid' : 'text-low opacity-60',
              )}
            >
              {column.note}
            </p>
          ))}
        </div>
      </div>
      <div ref={run} aria-hidden className="h-[90vh]" />
    </div>
  );
}
