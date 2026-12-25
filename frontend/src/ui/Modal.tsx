import { useEffect, useRef, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { AnimatePresence, motion, PresenceContext, useDragControls, type PanInfo } from 'framer-motion';
import { X } from 'lucide-react';
import { cn } from '@/lib/cn';
import { useScrollLock } from '@/hooks/useScrollLock';
import { IconButton } from './Button';

type ModalProps = {
  open: boolean;
  onClose: () => void;
  title?: string;
  children: ReactNode;
  wide?: boolean;
};

/** What a dialog owes the page behind it: that page stops scrolling, the keyboard
 *  moves into the dialog and back to what opened it, and keys reach only the
 *  dialog on top (Escape on a form over an order must not close the order). */
function useDialog(open: boolean, onClose: () => void) {
  const panel = useRef<HTMLDivElement>(null);
  useScrollLock(open);
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (Array.from(document.querySelectorAll('[role=dialog]')).pop() !== panel.current) return;
      if (e.key === 'Escape') onClose();
      // Tab past the last field comes round again
      if (e.key === 'Tab' && !panel.current?.contains(document.activeElement)) panel.current?.focus();
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [open, onClose]);
  useEffect(() => {
    if (!open) return;
    const opener = document.activeElement as HTMLElement | null;
    panel.current?.focus({ preventScroll: true });
    return () => opener?.focus({ preventScroll: true });
  }, [open]);
  return panel;
}

// dims and softly defocuses what is behind, so the sheet is the one thing in front
const scrim = 'absolute inset-0 bg-ink-950/40 backdrop-blur-[6px]';

/** Flick a sheet past the threshold (or fast enough) to dismiss it. */
const shouldDismiss = (info: PanInfo, axis: 'x' | 'y') =>
  info.offset[axis] > 110 || info.velocity[axis] > 700;

/** Thumb target that starts the drag — the only place a sheet gesture begins,
 *  so scrolling the sheet body never fights the dismissal. */
function Grabber({ onPointerDown }: { onPointerDown: (e: React.PointerEvent) => void }) {
  return (
    <div
      aria-hidden
      onPointerDown={onPointerDown}
      className="flex shrink-0 cursor-grab touch-none justify-center pb-1 pt-2.5 active:cursor-grabbing sm:hidden"
    >
      <span className="h-[5px] w-10 rounded-full bg-low/35" />
    </div>
  );
}

/** Keeps what a dialog shows out of its exit. A shared pill (layoutId) that moved
 *  while the dialog closed never reports itself gone, and the closed dialog's
 *  layer stayed over the page: every tap was dead until a reload. */
function DialogBody({ children }: { children: ReactNode }) {
  return <PresenceContext.Provider value={null}>{children}</PresenceContext.Provider>;
}

export function Modal({ open, onClose, title, children, wide }: ModalProps) {
  const panel = useDialog(open, onClose);
  const drag = useDragControls();
  return createPortal(
    <AnimatePresence>
      {open && (
        <div className="fixed inset-0 z-50 flex items-end justify-center p-0 sm:items-center sm:p-6">
          <motion.button
            aria-label="Close"
            className={scrim}
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
            onClick={onClose}
          />
          <motion.div
            ref={panel}
            tabIndex={-1}
            role="dialog"
            aria-modal
            aria-label={title}
            className={cn(
              'glass-nav sheen relative flex max-h-[92dvh] w-full flex-col rounded-t-xl shadow-float outline-none sm:rounded-xl',
              wide ? 'sm:max-w-3xl' : 'sm:max-w-lg',
            )}
            initial={{ opacity: 0, y: 40, scale: 0.96 }}
            animate={{ opacity: 1, y: 0, scale: 1 }}
            exit={{ opacity: 0, y: 28, scale: 0.98 }}
            transition={{ type: 'spring', stiffness: 380, damping: 34, mass: 0.9 }}
            drag="y"
            dragListener={false}
            dragControls={drag}
            dragConstraints={{ top: 0, bottom: 0 }}
            dragElastic={{ top: 0, bottom: 0.55 }}
            onDragEnd={(_, info) => shouldDismiss(info, 'y') && onClose()}
          >
            <Grabber onPointerDown={(e) => drag.start(e)} />
            {title && (
              <div className="flex shrink-0 items-center justify-between gap-4 border-b px-5 py-3 sm:py-3.5">
                <h2 className="text-[17px] font-semibold tracking-snug text-hi">{title}</h2>
                <IconButton label="Close" onClick={onClose}>
                  <X className="size-[18px]" />
                </IconButton>
              </div>
            )}
            <div className="overflow-y-auto overscroll-contain p-5 pb-[calc(1.25rem+env(safe-area-inset-bottom))] sm:pb-5">
              <DialogBody>{children}</DialogBody>
            </div>
          </motion.div>
        </div>
      )}
    </AnimatePresence>,
    document.body,
  );
}

/** Side drawer on desktop, bottom sheet on mobile — order details & buyer checkout. */
export function Sheet({
  open,
  onClose,
  title,
  children,
  side = 'right',
}: ModalProps & { side?: 'right' | 'bottom' }) {
  const panel = useDialog(open, onClose);
  const drag = useDragControls();
  const fromRight = side === 'right';
  return createPortal(
    <AnimatePresence>
      {open && (
        <div className={cn('fixed inset-0 z-50 flex', fromRight ? 'justify-end' : 'items-end justify-center')}>
          <motion.button
            aria-label="Close"
            className={scrim}
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
            onClick={onClose}
          />
          <motion.div
            ref={panel}
            tabIndex={-1}
            role="dialog"
            aria-modal
            aria-label={title}
            className={cn(
              'glass-nav sheen relative flex flex-col overflow-hidden shadow-float outline-none',
              fromRight
                ? 'h-dvh w-full max-w-xl sm:my-2 sm:mr-2 sm:h-[calc(100dvh-1rem)] sm:rounded-xl'
                : 'max-h-[94dvh] w-full max-w-2xl rounded-t-xl',
            )}
            initial={fromRight ? { x: '100%' } : { y: '100%' }}
            animate={{ x: 0, y: 0 }}
            exit={fromRight ? { x: '100%' } : { y: '100%' }}
            transition={{ type: 'spring', stiffness: 340, damping: 36 }}
            drag={fromRight ? 'x' : 'y'}
            dragListener={false}
            dragControls={drag}
            dragConstraints={{ top: 0, bottom: 0, left: 0, right: 0 }}
            dragElastic={fromRight ? { left: 0, right: 0.55 } : { top: 0, bottom: 0.55 }}
            onDragEnd={(_, info) => shouldDismiss(info, fromRight ? 'x' : 'y') && onClose()}
          >
            {!fromRight && <Grabber onPointerDown={(e) => drag.start(e)} />}
            <div
              onPointerDown={(e) => fromRight && drag.start(e)}
              className={cn(
                'flex shrink-0 items-center justify-between gap-4 border-b px-5 py-3.5',
                fromRight && 'touch-pan-y',
              )}
            >
              <h2 className="truncate text-[17px] font-semibold tracking-snug text-hi">{title}</h2>
              <IconButton label="Close" onClick={onClose}>
                <X className="size-[18px]" />
              </IconButton>
            </div>
            <div className="flex-1 overflow-y-auto overscroll-contain p-5 pb-[calc(1.25rem+env(safe-area-inset-bottom))]">
              <DialogBody>{children}</DialogBody>
            </div>
          </motion.div>
        </div>
      )}
    </AnimatePresence>,
    document.body,
  );
}
