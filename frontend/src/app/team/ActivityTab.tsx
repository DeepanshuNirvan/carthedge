import { Link, useSearchParams } from 'react-router-dom';
import { History } from 'lucide-react';
import { useActivity } from '@/api/team';
import type { ActivityLine, Member } from '@/api/types';
import { formatDate } from '@/lib/date';
import { facts, kinds, sentence } from '@/strings/activity';
import { roles } from '@/strings/team';
import { Avatar } from '@/ui/Avatar';
import { Button } from '@/ui/Button';
import { Card } from '@/ui/Card';
import { EmptyState } from '@/ui/EmptyState';
import { Field, Input, Select } from '@/ui/Input';
import { LoadMore } from '@/ui/LoadMore';
import { SkeletonRows } from '@/ui/Skeleton';

const timeOf = new Intl.DateTimeFormat('en-IN', { hour: 'numeric', minute: '2-digit' });
const keys = ['kind', 'person', 'from', 'to'] as const;

function byDay(lines: ActivityLine[]) {
  const days: { day: string; lines: ActivityLine[] }[] = [];
  for (const l of lines) {
    const day = formatDate(l.createdAt);
    if (days[days.length - 1]?.day !== day) days.push({ day, lines: [] });
    days[days.length - 1].lines.push(l);
  }
  return days;
}

/** Orders open from the log: the first thing an owner does after reading a line about one. */
const opensOrder = (l: ActivityLine) =>
  /^(order|payment|refund|return|invoice)\./.test(l.action) && l.targetId;

function Line({ line, onPerson }: { line: ActivityLine; onPerson: (id: string) => void }) {
  const more = facts(line);
  return (
    <li className="flex gap-3 px-4 py-3 sm:px-5">
      <Avatar name={line.actor} className="size-8" />
      <div className="min-w-0 flex-1">
        <p className="break-words text-sm leading-snug text-mid">
          {/* the way to everything one person did, also someone who has left the team */}
          <button
            type="button"
            onClick={() => onPerson(line.staffId ?? 'owner')}
            className="font-semibold text-hi hover:underline"
          >
            {line.actor}
          </button>{' '}
          {sentence(line)}
        </p>
        {more.length > 0 && (
          <p className="mt-0.5 break-words text-caption leading-relaxed text-mid">{more.join('. ')}</p>
        )}
        <p className="mt-0.5 text-caption text-low">
          <span className="tnum">{timeOf.format(new Date(line.createdAt))}</span>
          {line.device && `, ${line.device}`}
          {line.action.startsWith('login.') && line.ip && `, IP ${line.ip}`}
        </p>
      </div>
      {opensOrder(line) && (
        <Link
          to={`/app/orders?order=${line.targetId}`}
          className="-my-1 flex min-h-11 shrink-0 items-center self-center px-1 text-caption font-medium text-jade-ink hover:underline"
        >
          Open
        </Link>
      )}
    </li>
  );
}

/** Who did what in the shop. Filters live in the URL, so a member's menu can link to theirs. */
export function ActivityTab({ members }: { members: Member[] }) {
  const [params, setParams] = useSearchParams();
  const filters = Object.fromEntries(keys.map((k) => [k, params.get(k) || undefined])) as Record<
    (typeof keys)[number],
    string | undefined
  >;
  const list = useActivity(filters);
  const filtering = keys.some((k) => filters[k]);
  const set = (k: string, v: string) => {
    if (v) params.set(k, v);
    else params.delete(k);
    setParams(params, { replace: true });
  };
  const clear = () => {
    keys.forEach((k) => params.delete(k));
    setParams(params, { replace: true });
  };

  return (
    <>
      <div className="mb-5 grid grid-cols-2 gap-3 lg:grid-cols-4">
        <Field label="Who">
          <Select value={filters.person ?? ''} onChange={(e) => set('person', e.target.value)}>
            <option value="">Everyone</option>
            <option value="owner">Owner</option>
            {members.map((m) => (
              <option key={m.id} value={m.id}>
                {m.name} ({roles[m.role].label})
              </option>
            ))}
            {filters.person &&
              filters.person !== 'owner' &&
              !members.some((m) => m.id === filters.person) && (
                <option value={filters.person}>{list.data?.[0]?.actor ?? 'Someone who left'}</option>
              )}
          </Select>
        </Field>
        <Field label="What">
          <Select value={filters.kind ?? ''} onChange={(e) => set('kind', e.target.value)}>
            {kinds.map((k) => (
              <option key={k.value} value={k.value}>
                {k.label}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="From">
          <Input
            type="date"
            max={filters.to}
            value={filters.from ?? ''}
            onChange={(e) => set('from', e.target.value)}
          />
        </Field>
        <Field label="To">
          <Input
            type="date"
            min={filters.from}
            value={filters.to ?? ''}
            onChange={(e) => set('to', e.target.value)}
          />
        </Field>
      </div>

      {list.isLoading ? (
        <Card className="p-5">
          <SkeletonRows rows={6} />
        </Card>
      ) : !list.data ? (
        <Card>
          <EmptyState
            icon={<History className="size-6" />}
            title="The activity did not load"
            message="Reload the page to try again."
          />
        </Card>
      ) : list.data.length === 0 ? (
        <Card>
          <EmptyState
            icon={<History className="size-6" />}
            title={filtering ? 'Nothing matches' : 'Nothing here yet'}
            message={
              filtering
                ? 'Try another person or a longer time.'
                : 'Every change you or your team make from now on is written here, with the name, time and device.'
            }
            action={
              filtering ? (
                <Button variant="secondary" size="sm" onClick={clear}>
                  Clear filters
                </Button>
              ) : undefined
            }
          />
        </Card>
      ) : (
        <>
          <div className="flex flex-col gap-5">
            {byDay(list.data).map(({ day, lines }) => (
              <section key={day}>
                <h2 className="mb-2 px-1 text-note font-semibold text-mid">{day}</h2>
                <Card>
                  <ul className="divide-y">
                    {lines.map((l) => (
                      <Line key={l.id} line={l} onPerson={(id) => set('person', id)} />
                    ))}
                  </ul>
                </Card>
              </section>
            ))}
          </div>
          <LoadMore list={list} noun="activity" />
          {!list.hasMore && (
            <p className="mt-4 px-1 text-caption text-low">
              Activity is kept for one year. Nobody in the shop can change it.
            </p>
          )}
        </>
      )}
    </>
  );
}
