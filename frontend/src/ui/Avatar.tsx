import { cn } from '@/lib/cn';
import { initials } from '@/lib/initials';

/** className carries the size: cn only joins, so a size set here would beat the caller's. */
export function Avatar({ name, src, className = 'size-9' }: { name: string; src?: string; className?: string }) {
  return src ? (
    <img src={src} alt={name} className={cn('shrink-0 rounded-full object-cover hairline', className)} />
  ) : (
    <span
      className={cn(
        'flex shrink-0 items-center justify-center rounded-full bg-jade-500/15 text-[13px] font-semibold tracking-snug text-jade-ink shadow-[inset_0_0_0_1px_rgb(var(--jade-500)/0.2)]',
        className,
      )}
    >
      {initials(name) || '?'}
    </span>
  );
}
