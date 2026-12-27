import { useState } from 'react';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { useForm } from 'react-hook-form';
import { zodResolver } from '@hookform/resolvers/zod';
import { z } from 'zod';
import { Seo } from '@/lib/seo';
import { emailSchema, phoneSchema } from '@/lib/validators';
import { login, forgotPassword } from '@/api/auth';
import { ApiError } from '@/api/http';
import type { ShopChoice } from '@/api/types';
import { useAuth } from '@/store/auth';
import { toast } from '@/store/ui';
import { AuthLayout } from './AuthLayout';
import { Field, Input, PasswordInput } from '@/ui/Input';
import { Button } from '@/ui/Button';
import { Bell, Check, ChevronRight, Info } from 'lucide-react';
import { roles } from '@/strings/team';
import { afterSignIn, buyPlanFromUrl } from '@/lib/buyIntent';

// owners sign in with their email or number, helpers with the number the owner added
const whoSchema = z
  .string()
  .trim()
  .min(1, 'Enter your email or mobile number')
  .superRefine((v, ctx) => {
    const as = v.includes('@') ? emailSchema : phoneSchema;
    if (!as.safeParse(v).success)
      ctx.addIssue({ code: 'custom', message: 'Enter a full email, or a 10-digit mobile number' });
  });
const loginSchema = z.object({ email: whoSchema, password: z.string().min(1, 'Password is required') });
type LoginForm = z.infer<typeof loginSchema>;

function AsidePitch() {
  return (
    <div className="max-w-md">
      <p className="text-d2 font-semibold text-hi">Welcome back. The stall stayed open.</p>
      <div className="mt-8 flex flex-col gap-2">
        {[
          { icon: Check, text: 'The assistant answered while you were away' },
          { icon: Bell, text: 'Orders are waiting for your approval' },
        ].map((n) => (
          <div
            key={n.text}
            className="glass-nav sheen flex w-fit items-center gap-3 rounded-[20px] py-2.5 pl-2.5 pr-4"
          >
            <span className="flex size-8 items-center justify-center rounded-full bg-jade-500 text-[rgb(var(--text-on-accent))]">
              <n.icon className="size-4" strokeWidth={2.5} aria-hidden />
            </span>
            <span className="text-[13.5px] font-medium text-hi">{n.text}</span>
          </div>
        ))}
      </div>
    </div>
  );
}

export default function LoginPage() {
  const navigate = useNavigate();
  const { state } = useLocation();
  const [busy, setBusy] = useState(false);
  const notice = useAuth((s) => s.notice);
  // a number that opens several shops: a CA's, or someone who helps two sellers
  const [shops, setShops] = useState<ShopChoice[] | null>(null);
  const {
    register,
    handleSubmit,
    getValues,
    formState: { errors },
  } = useForm<LoginForm>({ resolver: zodResolver(loginSchema) });

  const signIn = async (data: LoginForm, pick?: string) => {
    setBusy(true);
    try {
      const choose = await login(data.email, data.password, pick);
      if (choose) return setShops(choose);
      navigate(state?.from ?? afterSignIn(buyPlanFromUrl()));
    } catch (e) {
      toast(
        'error',
        'Could not sign in',
        e instanceof ApiError ? e.message : 'Check your connection and retry.',
      );
    } finally {
      setBusy(false);
    }
  };

  const onForgot = async () => {
    const email = getValues('email');
    if (!email) {
      toast('info', 'Enter your email first', 'Type your account email, then tap forgot password.');
      return;
    }
    if (!email.includes('@')) {
      toast(
        'info',
        'Two ways back in',
        'Shop owners: type your email here instead. Helpers: ask the shop owner to reset yours.',
      );
      return;
    }
    try {
      await forgotPassword(email);
      toast('success', 'Check your email', 'If that address has an account, a reset link is on its way.');
    } catch (e) {
      toast('error', 'Reset link not sent', e instanceof Error ? e.message : undefined);
    }
  };

  return (
    <AuthLayout aside={<AsidePitch />}>
      <Seo
        title="Log in | CartHedge"
        description="Sign in to your CartHedge seller workspace."
        path="/app/login"
        noIndex
      />
      <h1 className="text-d3 font-semibold text-hi">{shops ? 'Which shop?' : 'Log in'}</h1>
      {shops ? (
        <>
          <p className="mt-2 text-[15px] text-mid">Your number opens more than one.</p>
          <ul className="mt-6 flex flex-col gap-2">
            {shops.map((s) => (
              <li key={s.id}>
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => void signIn(getValues(), s.id)}
                  className="flex min-h-14 w-full items-center gap-3 rounded-lg px-4 py-3 text-left transition-colors duration-micro hairline hover:bg-field/5 disabled:opacity-50"
                >
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-title font-semibold text-hi">{s.shop}</span>
                    <span className="block text-note text-mid">{roles[s.as].label}</span>
                  </span>
                  <ChevronRight className="size-5 shrink-0 text-low" aria-hidden />
                </button>
              </li>
            ))}
          </ul>
          <button
            type="button"
            onClick={() => setShops(null)}
            className="mt-2 min-h-11 text-sm text-mid hover:text-hi"
          >
            Use another login
          </button>
        </>
      ) : (
        <>
          <p className="mt-2 text-[15px] text-mid">Pick up where the assistant left off.</p>
          {notice && (
            <p
              role="status"
              className="mt-6 flex gap-3 rounded-lg bg-gold-400/10 p-4 text-sm leading-relaxed text-hi ring-1 ring-inset ring-gold-400/22"
            >
              <Info className="mt-0.5 size-4 shrink-0 text-gold-ink" aria-hidden />
              <span className="first-letter:uppercase">{notice}</span>
            </p>
          )}
          <form
            onSubmit={handleSubmit((data) => signIn(data))}
            className="mt-8 flex flex-col gap-5"
            noValidate
          >
            <Field label="Email or mobile number" error={errors.email?.message}>
              <Input
                type="text"
                autoCapitalize="none"
                spellCheck={false}
                autoComplete="username"
                {...register('email')}
              />
            </Field>
            <Field label="Password" error={errors.password?.message}>
              <PasswordInput autoComplete="current-password" {...register('password')} />
            </Field>
            <Button type="submit" size="lg" loading={busy} className="mt-1">
              Log in
            </Button>
          </form>
          <div className="mt-4 flex items-center justify-between text-sm">
            <button onClick={onForgot} className="min-h-11 text-mid transition-colors hover:text-hi">
              Forgot password?
            </button>
            <Link
              to={buyPlanFromUrl() ? `/app/register?plan=${buyPlanFromUrl()}` : '/app/register'}
              className="flex min-h-11 items-center font-medium text-jade-ink hover:underline"
            >
              Start free trial
            </Link>
          </div>
        </>
      )}
    </AuthLayout>
  );
}
