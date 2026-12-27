import { forwardRef, useState, type InputHTMLAttributes } from 'react';
import { useForm } from 'react-hook-form';
import { zodResolver } from '@hookform/resolvers/zod';
import { z } from 'zod';
import { Check, Copy, MessageCircle } from 'lucide-react';
import { useBusiness } from '@/api/business';
import { isConflict } from '@/api/http';
import { useAccess, useTeamMutations } from '@/api/team';
import { allPerms, type Member, type Team } from '@/api/types';
import { useCopy } from '@/hooks/useCopy';
import { cn } from '@/lib/cn';
import { phoneSchema, whatsappHref } from '@/lib/validators';
import { toast } from '@/store/ui';
import { permInfo, permList, roleOrder, rolePerms, roles } from '@/strings/team';
import { Button } from '@/ui/Button';
import { buttonLink } from '@/ui/buttonLink';
import { Field, Input } from '@/ui/Input';
import { Modal } from '@/ui/Modal';
import { ToggleRow } from '../settings/form';

const passwordSchema = z
  .string()
  .trim()
  .min(8, 'Use at least 8 characters')
  .max(72, 'Keep it under 72 characters');

const schema = z
  .object({
    name: z.string().trim().min(1, 'Enter their name').max(60, 'Keep it under 60 characters'),
    mobile: phoneSchema,
    role: z.enum(['admin', 'manager', 'packer', 'chat', 'accountant', 'custom']),
    perms: z.array(z.enum(allPerms)),
    hidePhones: z.boolean(),
    password: passwordSchema.nullable(), // null = send a link
  })
  .refine((v) => v.role !== 'custom' || v.perms.length > 0, {
    path: ['perms'],
    message: 'Tick at least one thing they can open',
  });
type Form = z.infer<typeof schema>;

/** What opens a login: a link where they pick a password, or the one the owner typed. */
export type Made = { member: Member; link?: string; password?: string };

const seatOf = (role: Member['role']) => (role === 'admin' || role === 'accountant' ? role : 'helper');

/** One of a few answers, with a line on what it means. */
const RadioCard = forwardRef<
  HTMLInputElement,
  InputHTMLAttributes<HTMLInputElement> & { label: string; blurb: string; on: boolean }
>(function RadioCard({ label, blurb, on, disabled, ...input }, ref) {
  return (
    <label
      className={cn(
        'flex min-h-11 items-start gap-3 rounded-lg p-3.5 transition-colors duration-micro has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-jade-400',
        on ? 'bg-jade-500/10 ring-1 ring-inset ring-jade-500/40' : 'hairline',
        disabled ? 'cursor-not-allowed opacity-60' : 'cursor-pointer hover:bg-[rgb(var(--field)/0.05)]',
      )}
    >
      <input
        ref={ref}
        type="radio"
        disabled={disabled}
        className="mt-0.5 size-4 shrink-0 accent-jade-500"
        {...input}
      />
      <span className="min-w-0">
        <span className="block text-sm font-medium text-hi">{label}</span>
        <span className="block text-caption leading-relaxed text-mid">{blurb}</span>
      </span>
    </label>
  );
});

/** How they get in. value is the password typed here, or null for a link. */
function WayIn({
  value,
  onChange,
  error,
}: {
  value: string | null;
  onChange: (password: string | null) => void;
  error?: string;
}) {
  return (
    <fieldset>
      <legend className="mb-1.5 text-note font-medium text-hi">How they get in</legend>
      <div className="grid gap-2 sm:grid-cols-2">
        <RadioCard
          name="wayIn"
          on={value === null}
          checked={value === null}
          onChange={() => onChange(null)}
          label="Send a link"
          blurb="They pick a password only they know"
        />
        <RadioCard
          name="wayIn"
          on={value !== null}
          checked={value !== null}
          onChange={() => onChange('')}
          label="Set a password"
          blurb="You pick it now and tell them"
        />
      </div>
      {value !== null && (
        <div className="mt-4">
          {/* plain text on purpose: the owner has to pass it on, and a browser
              must not save it over their own login */}
          <Field
            label="Their password"
            error={error}
            hint="At least 8 characters. They can change it under My login."
          >
            <Input
              autoComplete="off"
              autoCapitalize="none"
              spellCheck={false}
              value={value}
              onChange={(e) => onChange(e.target.value)}
            />
          </Field>
        </div>
      )}
    </fieldset>
  );
}

/** Add a login, or change what one may open. */
export function MemberDialog({
  member,
  team,
  onClose,
  onAdded,
}: {
  member?: Member;
  team: Team;
  onClose: () => void;
  onAdded: (made: Made) => void;
}) {
  const { owner } = useAccess();
  const { add, update } = useTeamMutations();
  const full = (role: Member['role']) => {
    const kind = seatOf(role);
    // someone already in that kind of seat keeps it
    if (member && seatOf(member.role) === kind) return false;
    return team.seats[kind].used >= team.seats[kind].limit;
  };
  const choices = roleOrder.filter((r) => r !== 'admin' || owner);
  const first = choices.find((r) => !full(r)) ?? 'packer';
  const {
    register,
    handleSubmit,
    watch,
    setValue,
    formState: { errors },
  } = useForm<Form>({
    resolver: zodResolver(schema),
    defaultValues: member
      ? {
          name: member.name,
          mobile: member.mobile,
          role: member.role,
          perms: member.perms,
          hidePhones: member.hidePhones,
          password: null,
        }
      : { name: '', mobile: '', role: first, perms: rolePerms[first], hidePhones: false, password: null },
  });
  const role = watch('role');
  const perms = watch('perms');

  const onSubmit = ({ password, ...form }: Form) => {
    if (member)
      update.mutate(
        { id: member.id, input: { ...form, rev: member.rev } },
        {
          onSuccess: () => {
            toast('success', `${form.name} saved`, 'It applies on their next tap.');
            onClose();
          },
          onError: (e) => {
            toast(
              'error',
              'Not saved',
              isConflict(e) ? `${e.message}. Open it again to see their change.` : e.message,
            );
            if (isConflict(e)) onClose();
          },
        },
      );
    else
      add.mutate(
        { ...form, password: password ?? undefined },
        {
          onSuccess: (made) => onAdded({ ...made, password: password ?? undefined }),
          onError: (e) => toast('error', 'Login not made', e.message),
        },
      );
  };

  return (
    <Modal open onClose={onClose} title={member ? `Change ${member.name}'s login` : 'Add a login'} wide>
      <form onSubmit={handleSubmit(onSubmit)} className="flex flex-col gap-5" noValidate>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Name" error={errors.name?.message} hint="Shown on every order they touch.">
            <Input autoComplete="off" {...register('name')} />
          </Field>
          <Field
            label="Mobile number"
            error={errors.mobile?.message}
            hint={
              member ? 'To use another number, remove this login and add a new one.' : 'They sign in with it.'
            }
          >
            <Input
              type="tel"
              inputMode="numeric"
              autoComplete="off"
              readOnly={!!member}
              {...register('mobile')}
            />
          </Field>
        </div>

        <fieldset>
          <legend className="mb-1.5 text-note font-medium text-hi">What they do</legend>
          <div className="grid gap-2 sm:grid-cols-2">
            {choices.map((r) => {
              const taken = full(r);
              return (
                <RadioCard
                  key={r}
                  value={r}
                  on={role === r}
                  label={roles[r].label}
                  blurb={taken ? 'Your plan has no more of these logins' : roles[r].blurb}
                  {...register('role', {
                    // the ticks start from the last role picked, so "Custom" is a small edit
                    onChange: (e) =>
                      e.target.value !== 'custom' &&
                      setValue('perms', rolePerms[e.target.value as Member['role']]),
                  })}
                  disabled={taken}
                />
              );
            })}
          </div>
        </fieldset>

        {role === 'custom' ? (
          <fieldset>
            <legend className="mb-1.5 text-note font-medium text-hi">What they can open</legend>
            <div className="grid gap-x-5 gap-y-1 sm:grid-cols-2">
              {allPerms.map((p) => (
                <label key={p} className="flex cursor-pointer items-start gap-3 py-2">
                  <input
                    type="checkbox"
                    value={p}
                    className="mt-0.5 size-4 shrink-0 accent-jade-500"
                    {...register('perms')}
                  />
                  <span className="min-w-0">
                    <span className="block text-sm font-medium text-hi">{permInfo[p].label}</span>
                    <span className="block text-caption leading-relaxed text-mid">{permInfo[p].blurb}</span>
                  </span>
                </label>
              ))}
            </div>
            {errors.perms && (
              <p role="alert" className="mt-1 text-xs font-medium text-danger-ink">
                {errors.perms.message}
              </p>
            )}
          </fieldset>
        ) : (
          role !== 'admin' && (
            <p className="text-note text-mid">
              Can open: <span className="font-medium text-hi">{permList(perms)}</span>
            </p>
          )
        )}

        {role !== 'admin' && (
          <ToggleRow
            checked={watch('hidePhones')}
            onChange={(v) => setValue('hidePhones', v, { shouldDirty: true })}
            title="Hide buyers' phone numbers"
          >
            They see 98••••••10 on orders, buyer lists and packing slips. A number the buyer types in a chat
            still shows.
          </ToggleRow>
        )}

        {!member && (
          <WayIn
            value={watch('password')}
            onChange={(v) =>
              setValue('password', v, { shouldDirty: true, shouldValidate: !!errors.password })
            }
            error={errors.password?.message}
          />
        )}

        <div className="flex flex-wrap gap-3 border-t pt-5">
          <Button type="submit" loading={add.isPending || update.isPending}>
            {member ? 'Save changes' : 'Make login'}
          </Button>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
        </div>
      </form>
    </Modal>
  );
}

/** A new link or password for someone who lost theirs, or never got in. */
export function ResetDialog({
  member,
  onClose,
  onMade,
}: {
  member: Member;
  onClose: () => void;
  onMade: (made: Made) => void;
}) {
  const { newLink, setPassword } = useTeamMutations();
  const [password, setPasswordText] = useState<string | null>(null);
  const [error, setError] = useState<string>();
  const { name } = member;
  const fresh = member.status === 'invited';
  const onError = (e: Error) => toast('error', 'Not changed', e.message);
  const go = () => {
    if (password === null) return newLink.mutate(member.id, { onSuccess: onMade, onError });
    const ok = passwordSchema.safeParse(password);
    if (!ok.success) return setError(ok.error.issues[0].message);
    setPassword.mutate(
      { id: member.id, password: ok.data },
      { onSuccess: (made) => onMade({ ...made, password: ok.data }), onError },
    );
  };
  return (
    <Modal open onClose={onClose} title={fresh ? `Let ${name} in again` : `Reset ${name}'s password`}>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          go();
        }}
        className="flex flex-col gap-5"
        noValidate
      >
        <p className="text-sm leading-relaxed text-mid">
          {fresh
            ? 'The link you sent before stops working.'
            : `This signs ${name} out, and the old password stops working.`}
        </p>
        <WayIn
          value={password}
          onChange={(v) => {
            setPasswordText(v);
            setError(undefined);
          }}
          error={error}
        />
        <div className="flex flex-wrap gap-3">
          <Button type="submit" loading={newLink.isPending || setPassword.isPending}>
            {password === null ? 'Make new link' : 'Set password'}
          </Button>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
        </div>
      </form>
    </Modal>
  );
}

/** What the owner passes on, from their own number, so the helper knows who it is from. */
export function HandOver({ made, onClose }: { made: Made; onClose: () => void }) {
  const { data: business } = useBusiness();
  const { copied, copy } = useCopy();
  const { member, link, password } = made;
  const [first] = member.name.split(' ');
  const shop = business?.name ?? 'our shop';
  const details = `Open: ${window.location.origin}/app/login\nMobile number: ${member.mobile}\nPassword: ${password}`;
  const message = password
    ? `Hi ${first}, this is your login for ${shop} on CartHedge.\n${details}`
    : `Hi ${first}, this is your login for ${shop} on CartHedge. Open the link, type your mobile number and choose a password. It works once: ${link}`;
  return (
    <Modal
      open
      onClose={onClose}
      title={password ? `${first} can log in now` : `Send ${first} the login link`}
    >
      <p className="text-sm leading-relaxed text-mid">
        {password
          ? `Send ${first} these. The password is not shown again after you close this.`
          : `${first} opens it, types ${member.mobile} and picks a password. The link works once, within 7 days, and only with that number.`}
      </p>
      <p className="mt-4 select-all whitespace-pre-line break-all rounded-lg p-3.5 font-mono text-caption text-hi neu-inset">
        {password ? details : link}
      </p>
      <div className="mt-5 flex flex-wrap gap-3">
        <a
          href={whatsappHref(member.mobile, message)}
          target="_blank"
          rel="noreferrer"
          className={buttonLink('primary')}
        >
          <MessageCircle className="size-4" aria-hidden /> Send on WhatsApp
        </a>
        <Button
          variant="secondary"
          icon={copied ? <Check className="size-4" /> : <Copy className="size-4" />}
          onClick={() =>
            copy(password ? details : (link ?? '')).catch(() =>
              toast('error', 'Could not copy', 'Press and hold the text to copy it.'),
            )
          }
        >
          {copied ? 'Copied' : password ? 'Copy details' : 'Copy link'}
        </Button>
      </div>
      <p className="mt-4 text-caption leading-relaxed text-low">
        {password
          ? `Lost it? Set a new one from ${first}'s menu.`
          : `Closed this too early? Make a new link from ${first}'s menu. The old one stops working.`}
      </p>
    </Modal>
  );
}
