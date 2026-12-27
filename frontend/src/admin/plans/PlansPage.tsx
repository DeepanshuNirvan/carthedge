import { useState } from 'react';
import { Pencil, Plus } from 'lucide-react';
import type { Capability, Plan } from '@/api/types';
import { useAdminPlanMutations, useAdminPlans } from '@/api/admin';
import { capabilityLabels } from '@/strings/capabilities';
import { toast } from '@/store/ui';
import { rupeesToPaise, paiseToRupees } from '@/lib/money';
import { PageHeader } from '@/app/shell/PageHeader';
import { Table, Td, Th, Tr } from '@/ui/Table';
import { Button, IconButton } from '@/ui/Button';
import { Field, Input, Textarea } from '@/ui/Input';
import { Switch } from '@/ui/Switch';
import { Modal } from '@/ui/Modal';
import { MoneyText } from '@/ui/MoneyText';
import { Badge } from '@/ui/Badge';
import { Skeleton } from '@/ui/Skeleton';

type PlanFormState = {
  code: string;
  name: string;
  priceMonthly: string;
  orderQuota: string;
  perOrderFee: string;
  aiChats: string;
  adminSeats: string;
  staffSeats: string;
  features: string;
  capabilities: Capability[];
  isCustom: boolean;
  active: boolean;
};

const empty: PlanFormState = {
  code: '',
  name: '',
  priceMonthly: '',
  orderQuota: '',
  perOrderFee: '',
  aiChats: '',
  adminSeats: '1',
  staffSeats: '0',
  features: '',
  capabilities: [],
  isCustom: false,
  active: true,
};

export default function PlansPage() {
  const { data, isLoading } = useAdminPlans();
  const plans = data?.plans;
  const allCapabilities = data?.capabilities ?? [];
  const { create, update } = useAdminPlanMutations();
  const [editing, setEditing] = useState<Plan | null>(null);
  const [open, setOpen] = useState(false);
  const [form, setForm] = useState<PlanFormState>(empty);

  const openFor = (plan: Plan | null) => {
    setEditing(plan);
    setForm(
      plan
        ? {
            code: plan.code,
            name: plan.name,
            priceMonthly: paiseToRupees(plan.priceMonthly),
            orderQuota: String(plan.orderQuota),
            perOrderFee: paiseToRupees(plan.perOrderFee),
            aiChats: String(plan.aiChats ?? 0),
            adminSeats: String(plan.adminSeats ?? 1),
            staffSeats: String(plan.staffSeats ?? 0),
            features: plan.features.join('\n'),
            capabilities: plan.capabilities ?? [],
            isCustom: plan.isCustom,
            active: plan.active ?? true,
          }
        : empty,
    );
    setOpen(true);
  };

  const toggleCapability = (c: Capability, on: boolean) =>
    setForm((f) => ({
      ...f,
      capabilities: on ? [...f.capabilities, c] : f.capabilities.filter((x) => x !== c),
    }));

  const submit = () => {
    // a blank or mistyped number would go live as 0: a free plan, no AI cap
    if (![form.code, form.name, form.priceMonthly, form.orderQuota, form.perOrderFee, form.aiChats].every((v) => v.trim())) {
      toast('error', 'Fill in the code, name, price, quota, fee and buyer chats', 'Use 0 where it does not apply.');
      return;
    }
    if (Number(form.adminSeats) < 1 || !form.staffSeats) {
      toast('error', 'Check the logins', 'At least 1 admin (the owner), and 0 or more helpers.');
      return;
    }
    const price = rupeesToPaise(form.priceMonthly);
    const fee = rupeesToPaise(form.perOrderFee);
    if (price === null || fee === null) {
      toast('error', 'Check the price and the extra order fee', 'Use numbers only, like 1499.');
      return;
    }
    const input = {
      code: form.code,
      name: form.name,
      priceMonthly: price,
      orderQuota: Number(form.orderQuota),
      perOrderFee: fee,
      aiChats: Number(form.aiChats),
      adminSeats: Number(form.adminSeats),
      staffSeats: Number(form.staffSeats),
      features: form.features.split('\n').map((f) => f.trim()).filter(Boolean),
      capabilities: form.capabilities,
      isCustom: form.isCustom,
      active: form.active,
    };
    const done = () => {
      toast('success', editing ? 'Plan updated' : 'Plan created');
      setOpen(false);
    };
    if (editing) {
      update.mutate({ id: editing.id, input }, { onSuccess: done, onError: (e) => toast('error', 'Save failed', e.message) });
    } else {
      create.mutate(input, { onSuccess: done, onError: (e) => toast('error', 'Create failed', e.message) });
    }
  };

  return (
    <>
      <PageHeader
        title="Plans"
        actions={
          <Button icon={<Plus className="size-4" />} onClick={() => openFor(null)}>
            New plan
          </Button>
        }
      />
      {isLoading ? (
        <Skeleton className="h-64" />
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>Plan</Th>
              <Th className="text-right">Price / mo</Th>
              <Th className="hidden text-right sm:table-cell">Orders</Th>
              <Th className="hidden text-right sm:table-cell">Chats</Th>
              <Th className="hidden text-right lg:table-cell">Logins</Th>
              <Th className="hidden text-right md:table-cell">Per-order fee</Th>
              <Th className="hidden xl:table-cell">Unlocks</Th>
              <Th className="hidden sm:table-cell">Flags</Th>
              <Th className="hidden text-right md:table-cell">Active subs</Th>
              <Th />
            </tr>
          </thead>
          <tbody>
            {plans?.map((p) => (
              <Tr key={p.id}>
                <Td>
                  <p className="font-medium text-hi">{p.name}</p>
                  <p className="font-mono text-xs text-low">{p.code}</p>
                </Td>
                <Td className="text-right">
                  <MoneyText paise={p.priceMonthly} />
                </Td>
                <Td className="hidden text-right tnum sm:table-cell">{p.orderQuota.toLocaleString('en-IN')}</Td>
                <Td className="hidden text-right tnum sm:table-cell">{p.aiChats ? p.aiChats.toLocaleString('en-IN') : 'No cap'}</Td>
                <Td className="hidden text-right tnum lg:table-cell">
                  {p.adminSeats ?? 1} + {p.staffSeats ?? 0}
                </Td>
                <Td className="hidden text-right md:table-cell">
                  <MoneyText paise={p.perOrderFee} />
                </Td>
                <Td className="hidden xl:table-cell">
                  <span className="flex flex-wrap gap-1">
                    {p.capabilities?.length ? (
                      p.capabilities.map((c) => (
                        <Badge key={c} tone="jade">
                          {capabilityLabels[c]?.label ?? c}
                        </Badge>
                      ))
                    ) : (
                      <span className="text-xs text-low">Core only</span>
                    )}
                  </span>
                </Td>
                <Td className="hidden sm:table-cell">
                  <span className="flex gap-1.5">
                    {p.isCustom && <Badge tone="gold">Custom</Badge>}
                    {p.active === false && <Badge tone="danger">Inactive</Badge>}
                  </span>
                </Td>
                <Td className="hidden text-right tnum md:table-cell">{p.activeSubscriptions ?? '-'}</Td>
                <Td className="text-right">
                  <IconButton label={`Edit ${p.name}`} onClick={() => openFor(p)}>
                    <Pencil className="size-4" />
                  </IconButton>
                </Td>
              </Tr>
            ))}
          </tbody>
        </Table>
      )}

      <Modal open={open} onClose={() => setOpen(false)} title={editing ? `Edit ${editing.name}` : 'New plan'}>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Code">
            <Input value={form.code} disabled={!!editing} onChange={(e) => setForm({ ...form, code: e.target.value })} />
          </Field>
          <Field label="Name">
            <Input value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} />
          </Field>
          <Field
            label="Price ₹/month, before GST"
            hint={editing ? 'Sellers already on autopay keep paying the old price until they set it up again' : undefined}
          >
            <Input inputMode="decimal" value={form.priceMonthly} onChange={(e) => setForm({ ...form, priceMonthly: e.target.value })} />
          </Field>
          <div className="grid grid-cols-2 gap-3">
            <Field label="Order quota">
              <Input inputMode="numeric" value={form.orderQuota} onChange={(e) => setForm({ ...form, orderQuota: e.target.value.replace(/\D/g, '') })} />
            </Field>
            <Field label="Fee ₹/extra order, before GST">
              <Input inputMode="decimal" value={form.perOrderFee} onChange={(e) => setForm({ ...form, perOrderFee: e.target.value })} />
            </Field>
          </div>
          <Field label="Buyer chats a period" hint="0 means no cap. One buyer, up to 12 AI replies in 3 days. Past it the assistant only drafts orders (20% more), then stops until renewal or a chat pack">
            <Input inputMode="numeric" value={form.aiChats} onChange={(e) => setForm({ ...form, aiChats: e.target.value.replace(/\D/g, '') })} />
          </Field>
          <div className="grid grid-cols-2 content-start gap-3">
            <Field label="Admins" hint="Counts the owner">
              <Input inputMode="numeric" value={form.adminSeats} onChange={(e) => setForm({ ...form, adminSeats: e.target.value.replace(/\D/g, '') })} />
            </Field>
            <Field label="Helper logins" hint="A CA login is free on every plan">
              <Input inputMode="numeric" value={form.staffSeats} onChange={(e) => setForm({ ...form, staffSeats: e.target.value.replace(/\D/g, '') })} />
            </Field>
          </div>
          <div className="sm:col-span-2">
            <fieldset>
              <legend className="mb-1.5 text-sm font-medium text-hi">Included features</legend>
              <p className="mb-2 text-xs text-low">
                Enforced by the API and by the seller app, unchecked features stay locked for everyone on this plan.
              </p>
              <div className="grid gap-1 rounded-lg bg-[rgb(var(--field)/0.04)] p-2 hairline sm:grid-cols-2">
                {allCapabilities.map((c) => (
                  <label key={c} className="flex items-start gap-2.5 rounded px-2 py-1.5 text-sm text-hi hover:bg-surface-3">
                    <input
                      type="checkbox"
                      checked={form.capabilities.includes(c)}
                      onChange={(e) => toggleCapability(c, e.target.checked)}
                      className="mt-0.5 size-4 shrink-0 accent-jade-500"
                    />
                    <span>
                      {capabilityLabels[c]?.label ?? c}
                      <span className="block text-xs text-low">{capabilityLabels[c]?.blurb}</span>
                    </span>
                  </label>
                ))}
              </div>
            </fieldset>
          </div>
          <div className="sm:col-span-2">
            <Field label="Pricing page bullets" hint="One per line, marketing copy only, does not unlock anything">
              <Textarea rows={4} value={form.features} onChange={(e) => setForm({ ...form, features: e.target.value })} />
            </Field>
          </div>
          <span className="flex items-center gap-2.5 text-sm text-hi">
            <Switch checked={form.isCustom} onChange={(isCustom) => setForm({ ...form, isCustom })} label="Custom plan" />
            Custom (hidden from pricing)
          </span>
          <span className="flex items-center gap-2.5 text-sm text-hi">
            <Switch checked={form.active} onChange={(active) => setForm({ ...form, active })} label="Active" />
            Active
          </span>
        </div>
        <Button className="mt-5" onClick={submit} loading={create.isPending || update.isPending}>
          {editing ? 'Save plan' : 'Create plan'}
        </Button>
      </Modal>
    </>
  );
}
