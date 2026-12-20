import { Link } from 'react-router-dom';
import { motion, useReducedMotion } from 'framer-motion';
import { ArrowUpRight } from 'lucide-react';
import { Seo } from '@/lib/seo';
import { hero as homeHero } from '@/strings/marketing';
import solutions from '@/strings/solutions.json';
import { cn } from '@/lib/cn';
import { buttonLink } from '@/ui/buttonLink';
import { Tilt } from '@/ui/Tilt';
import { MarketingBackground } from '../MarketingBackground';
import { MarketingNav } from '../MarketingNav';
import { Footer } from '../Footer';
import { FaqList } from '../FaqList';
import { Reveal, RevealGroup, RevealItem, SectionHead } from '../Section';
import { Steps } from '../sections/TrustAndGuides';
import { FinalCta } from '../sections/FinalCta';

type Item = { title: string; copy: string };
type Block =
  | { kind: 'ledger'; title: string; sub?: string; items: Item[] }
  | { kind: 'steps'; title: string; items: Item[] }
  | { kind: 'text'; title: string; copy: string };
type Solution = {
  slug: string;
  label: string;
  seo: { title: string; description: string };
  hero: { title: string; titleAccent: string; sub: string };
  sections: Block[];
  faqs: { q: string; a: string }[];
};

const solutionPages = solutions.pages as Solution[];

const ease = [0.16, 1, 0.3, 1] as const;
const section = 'relative mx-auto w-full max-w-6xl px-5 py-12 sm:px-8 sm:py-20';

// One page per search phrase sellers type. Title, description and FAQ schema
// match what the server injects for crawlers (internal/web solutionMeta), both
// read from strings/solutions.json.
export default function SolutionPage({ slug }: { slug: string }) {
  const page = solutionPages.find((p) => p.slug === slug)!;
  const reduced = useReducedMotion();
  const related = [
    ...solutionPages.filter((p) => p.slug !== page.slug).map((p) => ({ href: `/${p.slug}`, label: p.label })),
    { href: '/services', label: 'For service businesses' },
  ];

  return (
    <div className="grain relative">
      <Seo
        title={page.seo.title}
        description={page.seo.description}
        path={`/${page.slug}`}
        jsonLd={{
          '@context': 'https://schema.org',
          '@type': 'FAQPage',
          mainEntity: page.faqs.map((f) => ({ '@type': 'Question', name: f.q, acceptedAnswer: { '@type': 'Answer', text: f.a } })),
        }}
      />
      <MarketingBackground />
      <MarketingNav />
      <main>
        <section className="relative mx-auto w-full max-w-6xl px-5 pb-6 pt-[calc(8.5rem+env(safe-area-inset-top))] sm:px-8 lg:pt-36">
          <h1 className="max-w-[20ch] text-hero font-semibold">
            {[page.hero.title, page.hero.titleAccent].map((line, i) => (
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
            <p className="max-w-[50ch] text-lead leading-relaxed text-mid sm:text-lg">{page.hero.sub}</p>
            <Tilt className="w-full sm:w-auto">
              <Link to="/app/register" className={cn(buttonLink('primary', 'lg'), 'w-full sm:w-auto')}>
                {homeHero.ctaPrimary}
              </Link>
            </Tilt>
          </motion.div>
          <p className="mt-4 text-note text-low">{homeHero.trial}</p>
        </section>

        {page.sections.map((block) => (
          <section key={block.title} className={section}>
            {block.kind === 'text' ? (
              <Reveal className="grid gap-6 lg:grid-cols-[1fr_1.1fr] lg:gap-16">
                <h2 className="max-w-[18ch] text-d3 font-semibold text-hi">{block.title}</h2>
                <p className="max-w-[58ch] text-base leading-relaxed text-mid sm:text-lg">{block.copy}</p>
              </Reveal>
            ) : (
              <>
                <SectionHead title={block.title} sub={block.kind === 'ledger' ? block.sub : undefined} />
                {block.kind === 'steps' ? (
                  <Steps items={block.items} />
                ) : (
                  // a ledger, not a row of cards: plain promises under one rule
                  <RevealGroup className="grid gap-x-10 gap-y-8 border-t pt-10 sm:grid-cols-2">
                    {block.items.map((item) => (
                      <RevealItem key={item.title}>
                        <h3 className="text-base font-semibold tracking-snug text-hi">{item.title}</h3>
                        <p className="mt-1.5 max-w-[46ch] text-copy leading-relaxed text-mid">{item.copy}</p>
                      </RevealItem>
                    ))}
                  </RevealGroup>
                )}
              </>
            )}
          </section>
        ))}

        <section className={section}>
          <div className="grid gap-10 lg:grid-cols-[0.85fr_1.15fr] lg:gap-16">
            <Reveal>
              <h2 className="max-w-[16ch] text-d3 font-semibold text-hi">{solutions.faqTitle}</h2>
            </Reveal>
            <Reveal delay={0.08}>
              <FaqList faqs={page.faqs} />
            </Reveal>
          </div>
        </section>

        <section className={section}>
          <nav aria-label={solutions.relatedTitle} className="grid gap-6 border-t pt-10 lg:grid-cols-[0.85fr_1.15fr] lg:gap-16">
            <h2 className="text-base font-semibold tracking-snug text-hi">{solutions.relatedTitle}</h2>
            <ul className="flex flex-col">
              {related.map((r) => (
                <li key={r.href} className="flex border-b last:border-b-0">
                  <Link
                    to={r.href}
                    className="group flex min-h-12 flex-1 items-center justify-between gap-4 text-copy text-mid transition-colors hover:text-hi"
                  >
                    {r.label}
                    <ArrowUpRight className="size-4 text-low transition-colors group-hover:text-jade-ink" aria-hidden />
                  </Link>
                </li>
              ))}
            </ul>
          </nav>
        </section>

        <FinalCta />
      </main>
      <Footer />
    </div>
  );
}
