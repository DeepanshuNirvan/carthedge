import { ChevronDown, CircleHelp } from 'lucide-react';
import type { ItemKind } from '@/api/types';

type Answer = { q: string; a: string; only?: ItemKind };

/** What sellers ask while they fill the sheet. The sheet's own "How to fill" tab goes column by column. */
const answers = (one: ItemKind): Answer[] => [
  {
    q: 'How do I fill it on a phone?',
    a: `Open it in the Google Sheets or WPS Office app. Write in the first tab, from row 2 down. Save it as Excel (.xlsx) and choose it here.`,
  },
  {
    q: 'How do I add sizes and colours?',
    a: 'Write one row for each, with the same product name and item code. Pink S, Pink M and Blue M are three rows. Each row can have its own price and stock.',
    only: 'product',
  },
  {
    q: 'What do I write for stock?',
    a: 'The number of pieces. 0 shows as sold out. If you do not count pieces, write yes or no. A new product with an empty cell shows as in stock.',
    only: 'product',
  },
  {
    q: 'How do I write the price of a service?',
    a: 'Pick a price type: Fixed price, Starting from or On request. For On request leave the price empty. Under Per, write what the price is for, like person or event.',
    only: 'service',
  },
  {
    q: 'What are the questions to ask?',
    a: 'What you need to know before you reply, like the event date. Put a ; between two questions and a * after one that must be answered. Up to 8.',
    only: 'service',
  },
  {
    q: 'How do I add photos?',
    a: `Upload the sheet first, then pick all your photos together. ${one === 'product' ? 'KUR01-pink.jpg goes to item code KUR01, colour Pink' : 'Bridal makeup-1.jpg goes to the service Bridal makeup'}. You can also add photos next to each ${one}. Photos pasted inside the sheet cannot be read.`,
  },
  {
    q: 'Can I use my own Excel sheet?',
    a: 'Yes, if it has a row of headings like Name and Price. Their order does not matter. If a column cannot be used, you are told after you upload.',
  },
  {
    q: 'What if some rows are wrong?',
    a: 'They are listed under To fix with the row number and the reason. Correct them in your sheet and upload the whole sheet again. The rest can go in meanwhile.',
  },
  {
    q: 'How do I change prices or stock later?',
    a: `Change the sheet and upload it again. A ${one} is found by its item code or its name, so it is not added twice. An empty cell keeps what is saved, and nothing is deleted.`,
  },
  {
    q: 'Can I add MRP, HSN or GST?',
    a: 'Yes, add a column with that name: MRP, HSN code, GST rate, Country of origin, Made or packed by. For another choice buyers make, name the column like this: Option: Material.',
    only: 'product',
  },
  {
    q: 'Can I add SAC code or GST?',
    a: 'Yes, add a column with that name: Item code, Available (yes or no), SAC code, GST rate.',
    only: 'service',
  },
];

export function ImportHelp({ kinds }: { kinds: ItemKind[] }) {
  return (
    <details className="group">
      <summary className="-mx-2 flex min-h-11 w-fit cursor-pointer items-center gap-2 rounded-sm px-2 text-ui font-medium text-jade-ink hover:underline">
        <CircleHelp className="size-4" />
        Help with the sheet
        <ChevronDown className="size-4 transition-transform duration-micro group-open:rotate-180" />
      </summary>
      <div className="mt-2 rounded-md bg-field/4 px-4 py-4">
        <dl className="grid gap-x-8 gap-y-5 sm:grid-cols-2">
          {answers(kinds[0])
            .filter((x) => !x.only || kinds.includes(x.only))
            .map((x) => (
              <div key={x.q}>
                <dt className="text-ui font-semibold text-hi">{x.q}</dt>
                <dd className="mt-1 text-ui text-mid">{x.a}</dd>
              </div>
            ))}
        </dl>
        <p className="mt-5 text-ui text-mid">
          Still stuck?{' '}
          <a href="/contact" target="_blank" rel="noreferrer" className="font-medium text-jade-ink underline-offset-2 hover:underline">
            Write to us
          </a>{' '}
          and we will help.
        </p>
      </div>
    </details>
  );
}
