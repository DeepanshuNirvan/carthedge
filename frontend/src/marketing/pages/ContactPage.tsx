import { useState } from 'react';
import { useForm } from 'react-hook-form';
import { zodResolver } from '@hookform/resolvers/zod';
import { z } from 'zod';
import { motion } from 'framer-motion';
import { CheckCircle2, Clock, Mail, MapPin, Phone } from 'lucide-react';
import { Seo } from '@/lib/seo';
import { contact } from '@/strings/marketing';
import { emailSchema, phoneSchema } from '@/lib/validators';
import { sendContactMessage, siteFallback, useSite } from '@/api/site';
import { toast } from '@/store/ui';
import { MarketingBackground } from '../MarketingBackground';
import { MarketingNav } from '../MarketingNav';
import { Footer } from '../Footer';
import { Field, Input, Textarea } from '@/ui/Input';
import { Button } from '@/ui/Button';

const contactSchema = z.object({
  name: z.string().trim().min(2, 'Your name helps us reply personally'),
  business: z.string().trim().min(2, 'Business name is required'),
  email: emailSchema,
  phone: phoneSchema,
  message: z.string().trim().min(12, 'A little more detail helps us help you'),
});

type ContactForm = z.infer<typeof contactSchema>;

export default function ContactPage() {
  const { data: site } = useSite();
  const email = site?.contact.email || siteFallback.contact.email;
  const [sent, setSent] = useState(false);
  const [busy, setBusy] = useState(false);
  const {
    register,
    handleSubmit,
    formState: { errors },
  } = useForm<ContactForm>({ resolver: zodResolver(contactSchema) });

  // lands in the admin console as a lead and pings the platform inbox
  const onSubmit = async (data: ContactForm) => {
    setBusy(true);
    try {
      await sendContactMessage(data);
      setSent(true);
    } catch (e) {
      toast('error', 'Could not send', e instanceof Error ? e.message : 'Try again in a moment.');
    } finally {
      setBusy(false);
    }
  };

  return (
    <div>
      <Seo
        title="Contact CartHedge | Talk to a human"
        description="Questions about CartHedge plans, migrations or custom volume pricing? We reply within a working day."
        path="/contact"
      />
      <MarketingBackground />
      <MarketingNav />
      <main className="mx-auto w-full max-w-6xl px-5 pb-10 pt-[calc(8.5rem+env(safe-area-inset-top))] sm:px-8 lg:pb-14">
        <h1 className="text-d1 font-semibold text-hi">{contact.title}</h1>
        <p className="mt-4 max-w-md text-lg leading-relaxed text-mid">{contact.sub}</p>

        <div className="mt-8 grid items-start gap-9 lg:grid-cols-[1.2fr_1fr] lg:gap-14">
          {sent ? (
            <motion.div
              initial={{ opacity: 0, scale: 0.96 }}
              animate={{ opacity: 1, scale: 1 }}
              className="panel flex items-center gap-3 rounded-xl p-5 text-jade-ink"
            >
              <CheckCircle2 className="size-6 shrink-0" />
              <p className="text-sm font-medium">{contact.form.success}</p>
            </motion.div>
          ) : (
            <form onSubmit={handleSubmit(onSubmit)} className="panel grid gap-5 rounded-xl p-5 sm:grid-cols-2 sm:p-7" noValidate>
              <Field label={contact.form.name} error={errors.name?.message}>
                <Input {...register('name')} autoComplete="name" maxLength={100} />
              </Field>
              <Field label={contact.form.business} error={errors.business?.message}>
                <Input {...register('business')} autoComplete="organization" maxLength={120} />
              </Field>
              <Field label={contact.form.email} error={errors.email?.message}>
                <Input type="email" {...register('email')} autoComplete="email" maxLength={254} />
              </Field>
              <Field label={contact.form.phone} error={errors.phone?.message}>
                <Input type="tel" {...register('phone')} autoComplete="tel" />
              </Field>
              <div className="sm:col-span-2">
                <Field label={contact.form.message} error={errors.message?.message}>
                  <Textarea rows={5} {...register('message')} maxLength={3000} />
                </Field>
              </div>
              <Button type="submit" size="lg" loading={busy} className="sm:col-span-2 sm:justify-self-start">
                {contact.form.submit}
              </Button>
            </form>
          )}

          <aside className="flex flex-col gap-6 lg:pt-7">
            <a
              href={`mailto:${email}`}
              className="group flex items-start gap-4 border-b pb-6"
            >
              <span className="flex size-11 shrink-0 items-center justify-center rounded-full bg-jade-500/12 text-jade-ink">
                <Mail className="size-5" aria-hidden />
              </span>
              <span>
                <span className="block text-title font-semibold text-hi group-hover:underline">
                  {email}
                </span>
                <span className="mt-0.5 block text-sm text-low">Best for detailed questions</span>
              </span>
            </a>
            <div className="flex items-start gap-4">
              <span className="flex size-11 shrink-0 items-center justify-center rounded-full bg-gold-400/14 text-gold-ink">
                <Clock className="size-5" aria-hidden />
              </span>
              <span>
                {site?.contact.supportHours && <span className="block text-title font-semibold text-hi">{site.contact.supportHours}</span>}
                <span className="mt-0.5 block text-sm text-low">We reply within a working day</span>
              </span>
            </div>
            {site?.contact.phone && (
              <a href={`tel:${site.contact.phone.replace(/[^\d+]/g, '')}`} className="group flex items-start gap-4 border-t pt-6">
                <span className="flex size-11 shrink-0 items-center justify-center rounded-full bg-jade-500/12 text-jade-ink">
                  <Phone className="size-5" aria-hidden />
                </span>
                <span>
                  <span className="block text-title font-semibold text-hi group-hover:underline">{site.contact.phone}</span>
                  <span className="mt-0.5 block text-sm text-low">During support hours</span>
                </span>
              </a>
            )}
            {site?.contact.address && (
              <div className="flex items-start gap-4 border-t pt-6">
                <span className="flex size-11 shrink-0 items-center justify-center rounded-full bg-gold-400/14 text-gold-ink">
                  <MapPin className="size-5" aria-hidden />
                </span>
                <address className="not-italic">
                  <span className="block text-sm font-medium text-low">Registered address</span>
                  <span className="mt-1 block whitespace-pre-line text-ui leading-relaxed text-hi">{site.contact.address}</span>
                </address>
              </div>
            )}
          </aside>
        </div>
      </main>
      <Footer />
    </div>
  );
}
