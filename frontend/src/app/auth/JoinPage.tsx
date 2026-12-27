import { useState } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { useForm } from 'react-hook-form';
import { zodResolver } from '@hookform/resolvers/zod';
import { z } from 'zod';
import { Seo } from '@/lib/seo';
import { phoneSchema } from '@/lib/validators';
import { invite, join } from '@/api/auth';
import { ApiError, unanswered } from '@/api/http';
import { useAuth } from '@/store/auth';
import { roles } from '@/strings/team';
import { AuthLayout } from './AuthLayout';
import { Field, Input, PasswordInput } from '@/ui/Input';
import { Button } from '@/ui/Button';
import { Skeleton } from '@/ui/Skeleton';

const schema = z.object({ mobile: phoneSchema, password: z.string().min(8, 'Use at least 8 characters') });
type JoinForm = z.infer<typeof schema>;

/** The link an owner shares with a new helper (/join?token=…), also after a forgotten password. */
export default function JoinPage() {
  const [params] = useSearchParams();
  const token = params.get('token') ?? '';
  const navigate = useNavigate();
  const signedInAs = useAuth((s) =>
    s.refreshToken ? (s.person?.id ? s.person.name : s.businessName) : null,
  );
  const [busy, setBusy] = useState(false);
  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['invite', token],
    queryFn: () => invite(token),
    enabled: !!token,
    retry: (n, e) => n < 2 && unanswered(e),
    // it says who is joining: nothing about that changes while they type
    staleTime: Infinity,
  });
  const {
    register,
    handleSubmit,
    setError,
    formState: { errors },
  } = useForm<JoinForm>({ resolver: zodResolver(schema) });

  const onSubmit = async (form: JoinForm) => {
    setBusy(true);
    try {
      await join(token, form.mobile, form.password);
      navigate('/app', { replace: true });
    } catch (e) {
      setError('root', {
        message: e instanceof ApiError ? e.message : 'Check your connection and try again.',
      });
    } finally {
      setBusy(false);
    }
  };

  return (
    <AuthLayout>
      <Seo
        title="Your login | CartHedge"
        description="Open the CartHedge login your shop owner made for you."
        path="/join"
        noIndex
      />
      {isLoading ? (
        <div className="flex flex-col gap-5" aria-busy>
          <Skeleton className="h-9 w-3/4" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="mt-4 h-11" />
          <Skeleton className="h-11" />
        </div>
      ) : data ? (
        <>
          <h1 className="text-d3 font-semibold text-hi">Hi {data.name}</h1>
          <p className="mt-2 text-lead text-mid">
            {data.shop} made you a login ({roles[data.role].label}). Type your number and choose a password.
          </p>
          {signedInAs && (
            <p className="mt-6 rounded-lg p-4 text-sm leading-relaxed text-mid hairline">
              {signedInAs} is signed in on this browser now. Opening your login signs that one out here.
            </p>
          )}
          <form onSubmit={handleSubmit(onSubmit)} className="mt-8 flex flex-col gap-5" noValidate>
            <Field
              label="Your mobile number"
              error={errors.mobile?.message}
              hint="The one the shop owner has. You sign in with it."
            >
              <Input type="tel" inputMode="numeric" autoComplete="tel-national" {...register('mobile')} />
            </Field>
            <Field
              label="Choose a password"
              error={errors.password?.message}
              hint="At least 8 characters. The owner cannot see it."
            >
              <PasswordInput autoComplete="new-password" {...register('password')} />
            </Field>
            {errors.root && (
              <p role="alert" className="text-sm leading-snug text-danger-ink">
                {errors.root.message}
              </p>
            )}
            <Button type="submit" size="lg" loading={busy}>
              Open my login
            </Button>
          </form>
        </>
      ) : (
        <>
          <h1 className="text-d3 font-semibold text-hi">
            {unanswered(error) ? 'This did not load' : 'This link does not work any more'}
          </h1>
          <p className="mt-2 text-copy leading-relaxed text-mid">
            {unanswered(error)
              ? 'Check your internet connection and try again.'
              : 'It was used already, ran out after 7 days, or the shop owner made a newer one. Ask them to send you a new link.'}
          </p>
          {unanswered(error) && (
            <Button className="mt-6" onClick={() => void refetch()}>
              Try again
            </Button>
          )}
          <Link
            to="/app/login"
            className="mt-4 flex min-h-11 items-center text-sm font-medium text-jade-ink hover:underline"
          >
            I have a password, log in
          </Link>
        </>
      )}
    </AuthLayout>
  );
}
