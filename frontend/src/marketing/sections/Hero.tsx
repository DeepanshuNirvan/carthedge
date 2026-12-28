import { Link } from 'react-router-dom';
import { motion, useReducedMotion } from 'framer-motion';
import { hero } from '@/strings/marketing';
import { cn } from '@/lib/cn';
import { buttonLink } from '@/ui/buttonLink';
import { Tilt } from '@/ui/Tilt';
import { HeroCounter } from '../HeroCounter';

const ease = [0.16, 1, 0.3, 1] as const;

export function Hero() {
  const reduced = useReducedMotion();

  return (
    <section
      id="product"
      className="relative mx-auto flex min-h-[min(100dvh,60rem)] w-full max-w-6xl flex-col justify-center px-5 pb-8 pt-[calc(8.5rem+env(safe-area-inset-top))] sm:px-8 lg:pb-10 lg:pt-32"
    >
      <h1 className="text-hero font-semibold">
        {[hero.title, hero.titleAccent].map((line, i) => (
          <span key={line} className="block overflow-hidden pb-1">
            <motion.span
              className={cn('block', i === 0 ? 'text-hi' : 'text-mid')}
              initial={reduced ? false : { y: '106%' }}
              animate={{ y: '0%' }}
              transition={{ duration: 0.95, delay: 0.08 + i * 0.12, ease }}
            >
              {line}
            </motion.span>
          </span>
        ))}
      </h1>

      <motion.div
        initial={reduced ? false : { opacity: 0, y: 12 }}
        animate={{ opacity: 1, y: 0 }}
        transition={{ duration: 0.8, delay: 0.32, ease }}
        className="mt-6 flex flex-col gap-7 lg:mt-7 lg:flex-row lg:items-end lg:justify-between"
      >
        <p className="max-w-[46ch] text-lead leading-relaxed text-mid sm:text-lg">{hero.sub}</p>
        <div className="flex flex-col gap-3 sm:flex-row sm:items-center">
          <Tilt className="w-full sm:w-auto">
            <Link to="/app/register" className={cn(buttonLink('primary', 'lg'), 'w-full sm:w-auto')}>
              {hero.ctaPrimary}
            </Link>
          </Tilt>
          <a href="#features" className={buttonLink('glass', 'lg')}>
            {hero.ctaSecondary}
          </a>
        </div>
      </motion.div>

      <motion.div
        initial={reduced ? false : { opacity: 0, y: 36 }}
        animate={{ opacity: 1, y: 0 }}
        transition={{ duration: 1.1, delay: 0.42, ease }}
        className="mt-10 lg:mt-12"
      >
        <HeroCounter />
      </motion.div>
    </section>
  );
}
