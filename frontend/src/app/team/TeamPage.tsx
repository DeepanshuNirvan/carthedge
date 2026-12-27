import { useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import {
  History,
  KeyRound,
  MoreVertical,
  PauseCircle,
  Pencil,
  PlayCircle,
  Trash2,
  UserPlus,
  UsersRound,
} from 'lucide-react';
import { usePlans, useSubscription } from '@/api/plans';
import { useAccess, useTeam, useTeamMutations } from '@/api/team';
import type { Device, Member, Team } from '@/api/types';
import { formatDate, timeAgo } from '@/lib/date';
import { toast } from '@/store/ui';
import { permList, roles } from '@/strings/team';
import { Avatar } from '@/ui/Avatar';
import { Badge } from '@/ui/Badge';
import { Button } from '@/ui/Button';
import { buttonLink } from '@/ui/buttonLink';
import { Card, CardHeader } from '@/ui/Card';
import { Dropdown, DropdownItem } from '@/ui/Dropdown';
import { EmptyState } from '@/ui/EmptyState';
import { Modal } from '@/ui/Modal';
import { SkeletonRows } from '@/ui/Skeleton';
import { Tabs } from '@/ui/Tabs';
import { PageHeader } from '../shell/PageHeader';
import { ActivityTab } from './ActivityTab';
import { HandOver, MemberDialog, ResetDialog, type Made } from './MemberDialog';

const seen = (d: Device) => `${d.name}, ${timeAgo(d.lastSeenAt)}`;

/** One line on where this login stands: signed in where, or what it is waiting for. */
function standing(m: Member) {
  if (m.status === 'invited')
    return m.inviteExpiresAt && new Date(m.inviteExpiresAt) < new Date()
      ? 'The link ran out. Make a new one.'
      : `Has not opened the link yet. It works till ${formatDate(m.inviteExpiresAt ?? '')}.`;
  if (m.status === 'paused') return 'Paused. Cannot sign in.';
  if (m.status === 'waiting')
    return 'Waiting: your plan has fewer logins now. It opens by itself when there is room.';
  return m.devices.length ? m.devices.map(seen).join('. ') : 'Not signed in anywhere';
}

const statusBadge: Partial<Record<Member['status'], { tone: 'gold' | 'neutral'; label: string }>> = {
  invited: { tone: 'gold', label: 'Link sent' },
  paused: { tone: 'neutral', label: 'Paused' },
  waiting: { tone: 'gold', label: 'Waiting' },
};

function MemberRow({
  member: m,
  onEdit,
  onLink,
  onRemove,
  onActivity,
}: {
  member: Member;
  onEdit: () => void;
  onLink: () => void;
  onRemove: () => void;
  onActivity: () => void;
}) {
  const { owner } = useAccess();
  const { pause } = useTeamMutations();
  const mine = owner || m.role !== 'admin'; // only the owner changes an admin
  const badge = statusBadge[m.status];
  const paused = m.status === 'paused';
  return (
    <li className="flex items-start gap-3 px-4 py-4 sm:px-5">
      <Avatar name={m.name} />
      <div className="min-w-0 flex-1">
        <p className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span className="break-words text-title font-semibold text-hi">{m.name}</span>
          <Badge>{roles[m.role].label}</Badge>
          {badge && <Badge tone={badge.tone}>{badge.label}</Badge>}
        </p>
        <p className="mt-1 text-note text-mid">
          <span className="tnum">{m.mobile}</span>
          {m.role !== 'admin' && `, opens ${permList(m.perms)}`}
          {m.hidePhones && '. Buyer numbers hidden'}
        </p>
        <p className="mt-0.5 text-note text-low">{standing(m)}</p>
      </div>
      <Dropdown
        trigger={
          <span className="flex size-11 items-center justify-center rounded-full text-low transition-colors hover:bg-[rgb(var(--field)/0.08)] hover:text-hi">
            <MoreVertical className="size-5" aria-hidden />
            <span className="sr-only">What to do with {m.name}</span>
          </span>
        }
      >
        <DropdownItem onClick={onActivity}>
          <History className="size-4" /> See activity
        </DropdownItem>
        {mine && (
          <>
            <DropdownItem onClick={onEdit}>
              <Pencil className="size-4" /> Change
            </DropdownItem>
            <DropdownItem onClick={onLink}>
              <KeyRound className="size-4" />{' '}
              {m.status === 'invited' ? 'New link or password' : 'Reset password'}
            </DropdownItem>
            <DropdownItem
              onClick={() =>
                pause.mutate(
                  { id: m.id, paused: !paused },
                  {
                    onSuccess: () =>
                      toast('success', paused ? `${m.name} can sign in again` : `${m.name} is signed out`),
                    onError: (e) => toast('error', 'Not changed', e.message),
                  },
                )
              }
            >
              {paused ? <PlayCircle className="size-4" /> : <PauseCircle className="size-4" />}{' '}
              {paused ? 'Open again' : 'Pause'}
            </DropdownItem>
            <DropdownItem danger onClick={onRemove}>
              <Trash2 className="size-4" /> Remove
            </DropdownItem>
          </>
        )}
      </Dropdown>
    </li>
  );
}

const seatNames = { admin: 'Admins, owner included', helper: 'Helpers', accountant: 'CA, free' } as const;

/** How many logins the plan has, and the next plan with more. */
function SeatsCard({ team }: { team: Team }) {
  const { data: plans } = usePlans();
  const { data: sub } = useSubscription();
  const { helper } = team.seats;
  const next =
    helper.used >= helper.limit
      ? plans?.find((p) => !p.isCustom && (p.staffSeats ?? 0) > helper.limit)
      : undefined;
  return (
    <Card className="p-5">
      <h2 className="text-title font-semibold text-hi">Logins on {sub?.planName ?? 'your plan'}</h2>
      <dl className="mt-3 flex flex-col gap-2 text-sm">
        {(['admin', 'helper', 'accountant'] as const).map((k) => {
          // the owner is the first admin; the server counts only the others
          const extra = k === 'admin' ? 1 : 0;
          const { used, limit } = team.seats[k];
          return (
            <div key={k} className="flex items-baseline justify-between gap-3">
              <dt className="text-mid">{seatNames[k]}</dt>
              <dd className="font-medium text-hi tnum">
                {used + extra} of {limit + extra}
              </dd>
            </div>
          );
        })}
      </dl>
      {next && (
        <p className="mt-4 border-t pt-4 text-note leading-relaxed text-mid">
          {next.name} gives you {next.staffSeats} helper logins.{' '}
          <Link to="/app/billing" className="font-medium text-jade-ink hover:underline">
            See plans
          </Link>
        </p>
      )}
    </Card>
  );
}

function OwnerCard({ devices }: { devices: Device[] }) {
  const { owner } = useAccess();
  return (
    <Card className="p-5">
      <h2 className="text-title font-semibold text-hi">
        {owner ? 'Where you are signed in' : 'Where the owner is signed in'}
      </h2>
      <ul className="mt-3 flex flex-col gap-2">
        {devices.map((d) => (
          <li key={d.name + d.signedInAt} className="text-sm text-hi">
            {d.name}
            <span className="block text-note text-low">
              Used {timeAgo(d.lastSeenAt)}
              {d.ip && `, IP ${d.ip}`}
            </span>
          </li>
        ))}
        {devices.length === 0 && <li className="text-note text-low">Shown after the next sign-in.</li>}
      </ul>
      <p className="mt-4 border-t pt-4 text-note leading-relaxed text-mid">
        The owner and admins can use one phone and one computer at a time. Everyone else uses one device:
        signing in on another one signs the first one out.
      </p>
    </Card>
  );
}

type Dialog =
  { kind: 'add' } | { kind: 'edit' | 'remove' | 'link'; member: Member } | ({ kind: 'share' } & Made);

function People({
  team,
  onActivity,
  dialog,
  setDialog,
}: {
  team: Team;
  onActivity: (id: string) => void;
  dialog: Dialog | null;
  setDialog: (d: Dialog | null) => void;
}) {
  const { remove } = useTeamMutations();
  const close = () => setDialog(null);
  const { members } = team;
  return (
    <div className="grid items-start gap-5 xl:grid-cols-[minmax(0,1fr)_20rem]">
      {members.length === 0 ? (
        <Card>
          <EmptyState
            icon={<UsersRound className="size-6" />}
            title="Only you can sign in"
            titleAs="h2"
            message={
              team.seats.helper.limit > 0
                ? 'Give your packing person or chat helper their own login. They see only what you allow, and you see what they did.'
                : 'Helper logins start on a bigger plan. Your CA can already have a free login to read invoices and sales.'
            }
            action={
              <div className="flex flex-wrap justify-center gap-3">
                <Button icon={<UserPlus className="size-4" />} onClick={() => setDialog({ kind: 'add' })}>
                  {team.seats.helper.limit > 0 ? 'Add a login' : 'Add your CA'}
                </Button>
                {team.seats.helper.limit === 0 && (
                  <Link to="/app/billing" className={buttonLink('secondary')}>
                    See plans
                  </Link>
                )}
              </div>
            }
          />
        </Card>
      ) : (
        <Card>
          <CardHeader title={members.length === 1 ? '1 person' : `${members.length} people`} />
          <ul className="mt-2 divide-y">
            {members.map((m) => (
              <MemberRow
                key={m.id}
                member={m}
                onActivity={() => onActivity(m.id)}
                onEdit={() => setDialog({ kind: 'edit', member: m })}
                onLink={() => setDialog({ kind: 'link', member: m })}
                onRemove={() => setDialog({ kind: 'remove', member: m })}
              />
            ))}
          </ul>
        </Card>
      )}
      <div className="grid gap-5 md:grid-cols-2 xl:grid-cols-1">
        <SeatsCard team={team} />
        <OwnerCard devices={team.ownerDevices} />
      </div>

      {(dialog?.kind === 'add' || dialog?.kind === 'edit') && (
        <MemberDialog
          member={dialog.kind === 'edit' ? dialog.member : undefined}
          team={team}
          onClose={close}
          onAdded={(made) => setDialog({ kind: 'share', ...made })}
        />
      )}
      {dialog?.kind === 'share' && <HandOver made={dialog} onClose={close} />}
      {dialog?.kind === 'link' && (
        <ResetDialog
          member={dialog.member}
          onClose={close}
          onMade={(made) => setDialog({ kind: 'share', ...made })}
        />
      )}
      {dialog?.kind === 'remove' && (
        <Modal open onClose={close} title={`Remove ${dialog.member.name}`}>
          <p className="text-sm leading-relaxed text-mid">
            {dialog.member.name} is signed out right away and cannot sign in again. What they did stays in the
            activity log.
          </p>
          <div className="mt-5 flex flex-wrap gap-3">
            <Button
              variant="danger"
              loading={remove.isPending}
              onClick={() =>
                remove.mutate(dialog.member.id, {
                  onSuccess: () => {
                    toast('success', `${dialog.member.name} removed`);
                    close();
                  },
                  onError: (e) => toast('error', 'Not removed', e.message),
                })
              }
            >
              Remove login
            </Button>
            <Button variant="ghost" onClick={close}>
              Keep it
            </Button>
          </div>
        </Modal>
      )}
    </div>
  );
}

export default function TeamPage() {
  const { data: team, isLoading } = useTeam();
  const [params, setParams] = useSearchParams();
  const [dialog, setDialog] = useState<Dialog | null>(null);
  const tab = params.get('tab') === 'activity' ? 'activity' : 'people';

  return (
    <>
      <PageHeader
        title="Team"
        subtitle="Everyone gets their own login and sees only what you allow."
        actions={
          <>
            <Tabs
              tabs={[
                { value: 'people', label: 'People' },
                { value: 'activity', label: 'Activity' },
              ]}
              value={tab}
              onChange={(t) => setParams(t === 'activity' ? { tab: t } : {}, { replace: true })}
            />
            {tab === 'people' && !!team?.members.length && (
              <Button icon={<UserPlus className="size-4" />} onClick={() => setDialog({ kind: 'add' })}>
                Add a login
              </Button>
            )}
          </>
        }
      />
      {tab === 'activity' ? (
        <ActivityTab members={team?.members ?? []} />
      ) : isLoading ? (
        <Card className="p-5">
          <SkeletonRows rows={4} />
        </Card>
      ) : (
        team && (
          <People
            team={team}
            dialog={dialog}
            setDialog={setDialog}
            onActivity={(person) => setParams({ tab: 'activity', person })}
          />
        )
      )}
    </>
  );
}
