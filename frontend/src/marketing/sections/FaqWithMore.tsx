import { Link } from 'react-router-dom';
import { ArrowUpRight } from 'lucide-react';
import solutions from '@/strings/solutions.json';
import { Section } from '../Section';
import { FaqList } from '../FaqList';

const pages = [
  ...solutions.pages.map((p) => ({ href: `/${p.slug}`, label: p.label })),
  { href: '/services', label: 'For service businesses' },
];

/**
 * The questions, with the way to CartHedge's other pages under their heading, so the
 * column beside a long list of answers is put to use. On phones the questions come first.
 */
export function FaqWithMore({ title, faqs, here }: { title: string; faqs: { q: string; a: string }[]; here: string }) {
  return (
    <Section>
      <div className="grid gap-y-8 lg:grid-cols-[0.85fr_1.15fr] lg:grid-rows-[auto_1fr] lg:gap-x-16">
        <h2 className="max-w-[16ch] text-d3 font-semibold text-hi">{title}</h2>
        <div className="lg:col-start-2 lg:row-span-2 lg:row-start-1">
          <FaqList faqs={faqs} />
        </div>
        <nav aria-label={solutions.relatedTitle} className="border-t pt-6">
          <h3 className="text-base font-semibold tracking-snug text-hi">{solutions.relatedTitle}</h3>
          <ul className="mt-2 flex flex-col">
            {pages
              .filter((p) => p.href !== here)
              .map((p) => (
                <li key={p.href} className="flex border-b last:border-b-0">
                  <Link
                    to={p.href}
                    className="group flex min-h-12 flex-1 items-center justify-between gap-4 text-copy text-mid transition-colors hover:text-hi"
                  >
                    {p.label}
                    <ArrowUpRight className="size-4 text-low transition-colors group-hover:text-jade-ink" aria-hidden />
                  </Link>
                </li>
              ))}
          </ul>
        </nav>
      </div>
    </Section>
  );
}
