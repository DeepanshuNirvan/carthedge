import { useEffect, useState } from 'react';
import { useFieldArray, useForm, type FieldNamesMarkedBoolean } from 'react-hook-form';
import { zodResolver } from '@hookform/resolvers/zod';
import { z } from 'zod';
import { Building2, ImagePlus, Plus, Trash2, X } from 'lucide-react';
import { gstRates, type ItemKind, type PriceKind, type Product, type ProductInput } from '@/api/types';
import { useProductMutations } from '@/api/products';
import { useBusiness } from '@/api/business';
import { get, isConflict } from '@/api/http';
import { uploadFile } from '@/api/uploads';
import { toast } from '@/store/ui';
import { rupeesToPaise, paiseToRupees } from '@/lib/money';
import { Modal } from '@/ui/Modal';
import { Field, Input, Select, Textarea } from '@/ui/Input';
import { Button, IconButton } from '@/ui/Button';
import { Switch } from '@/ui/Switch';
import { Tabs } from '@/ui/Tabs';
import { FileDropzone } from '@/ui/FileDropzone';
import { ConflictDialog } from '../shell/ConflictDialog';
import { checkOptions, emptyOptions, optionsFrom, optionsInput, OptionsEditor, type OptionsState } from './OptionsEditor';

/** Room for a few photos of every colour as well as the general shots. */
const MAX_PHOTOS = 12;

const rupees = (msg: string) =>
  z.string().refine((s) => s === '' || rupeesToPaise(s) !== null, msg);
// empty = not counted (the in-stock switch alone decides)
const count = z.string().refine((s) => s === '' || /^\d{1,6}$/.test(s), 'Whole number, or empty');
const qtyOf = (s: string) => (s === '' ? -1 : Number(s));
const qtyText = (n: number | undefined) => (n === undefined || n < 0 ? '' : String(n));

const productSchema = z
  .object({
    kind: z.enum(['product', 'service']),
    priceKind: z.enum(['fixed', 'from', 'quote']),
    priceUnit: z.string().trim().max(30, 'Keep it short, like "per person"'),
    ask: z.array(z.object({ label: z.string().trim().max(60, 'Keep each question under 60 characters'), required: z.boolean() })),
    name: z.string().min(2, 'A name is required'),
    description: z.string(),
    category: z.string().trim().max(60, 'Keep the category short'),
    price: rupees('Enter a valid price'),
    resellerPrice: rupees('Enter a valid price'),
    comparePrice: rupees('Enter a valid price'),
    sku: z.string(),
    images: z.array(z.string()),
    inStock: z.boolean(),
    trending: z.boolean(),
    stockQty: count,
    details: z.array(z.object({ label: z.string().max(40), value: z.string().max(300) })),
    sizeChart: z.string(),
    hsn: z.string().refine((s) => s === '' || /^\d{4}(\d{2}){0,2}$/.test(s), '4, 6 or 8 digits'),
    gstRate: z.string(),
    mrp: rupees('Enter a valid MRP'),
    originCountry: z.string().trim().max(60, 'Keep it under 60 characters'),
    manufacturer: z.string().trim().max(300, 'Keep it under 300 characters'),
  })
  // a price "on request" is shared by the owner per enquiry; everything else needs one
  .refine((v) => (v.kind === 'service' && v.priceKind === 'quote') || (rupeesToPaise(v.price) ?? 0) > 0, {
    path: ['price'],
    message: 'Price is required',
  })
  .refine((v) => v.kind !== 'service' || new Set(v.ask.map((q) => q.label.toLowerCase())).size === v.ask.length || v.ask.some((q) => !q.label), {
    path: ['ask'],
    message: 'Two questions are the same',
  })
  // selling above the printed maximum retail price is not allowed
  // buyers never see an old price that is not higher
  .refine((v) => v.kind === 'service' || !rupeesToPaise(v.comparePrice) || (rupeesToPaise(v.price) ?? 0) < (rupeesToPaise(v.comparePrice) ?? 0), {
    path: ['comparePrice'],
    message: 'Must be more than the price',
  })
  .refine((v) => v.kind === 'service' || !v.mrp || (rupeesToPaise(v.price) ?? 0) <= (rupeesToPaise(v.mrp) ?? 0), {
    path: ['mrp'],
    message: "The price can't be more than the MRP",
  });
type ProductFormValues = z.infer<typeof productSchema>;
type Dirty = Partial<Readonly<FieldNamesMarkedBoolean<ProductFormValues>>>;

/**
 * Stock is sent on an edit only when the seller changed it: orders draw it down
 * while the form is open, and resending the old number would undo those sales.
 */
const toInput = (v: ProductFormValues, dirty: Dirty | null, options: OptionsState, editing: Product | null): ProductInput => ({
  kind: v.kind,
  // only a service can start "from" a price or be quoted per enquiry
  priceKind: v.kind === 'service' ? v.priceKind : 'fixed',
  priceUnit: v.kind === 'service' ? v.priceUnit : '',
  ask: v.kind === 'service' ? v.ask.filter((q) => q.label) : [],
  name: v.name,
  description: v.description,
  category: v.category,
  price: v.kind === 'service' && v.priceKind === 'quote' ? 0 : (rupeesToPaise(v.price) ?? 0),
  resellerPrice: v.resellerPrice ? (rupeesToPaise(v.resellerPrice) ?? 0) : 0,
  comparePrice: v.comparePrice ? (rupeesToPaise(v.comparePrice) ?? 0) : 0,
  sku: v.sku,
  images: v.images,
  // like the count: sent only when touched, so a save never undoes what orders did meanwhile
  inStock: !dirty || dirty.inStock ? v.inStock : undefined,
  trending: v.trending,
  stockQty: !dirty || dirty.stockQty ? qtyOf(v.stockQty) : undefined,
  // what this edit started from: a colleague's save or a sale meanwhile is shown, not undone
  rev: editing?.rev,
  stockWas: editing?.stockQty,
  ...optionsInput(options, v.images, editing),
  details: v.details.filter((d) => d.label.trim() || d.value.trim()),
  sizeChart: v.sizeChart,
  hsn: v.hsn,
  gstRate: v.gstRate === '' ? -1 : Number(v.gstRate),
  mrp: v.mrp ? (rupeesToPaise(v.mrp) ?? 0) : 0,
  originCountry: v.originCountry,
  manufacturer: v.manufacturer,
});

/** Starter questions a seller can tap in and then edit; nothing in the backend knows these trades. */
const askPresets: { name: string; labels: string[] }[] = [
  { name: 'Trip', labels: ['Travel dates', 'Number of people', 'Starting city'] },
  { name: 'Event', labels: ['Event date', 'Venue and city', 'Number of guests'] },
  { name: 'Transport', labels: ['Pickup location', 'Drop location', 'Date and time'] },
  { name: 'Appointment', labels: ['Preferred date and time', 'What you need done'] },
  { name: 'Class', labels: ['Preferred days and time', 'Beginner or experienced'] },
];
const MAX_QUESTIONS = 8;

const priceKinds: { value: PriceKind; label: string }[] = [
  { value: 'fixed', label: 'Fixed price' },
  { value: 'from', label: 'Starting from' },
  { value: 'quote', label: 'On request' },
];

const countries = ['India', 'China', 'Bangladesh', 'Vietnam', 'Sri Lanka', 'Nepal', 'Thailand', 'Indonesia', 'Turkey', 'Italy'];

export function ProductForm({ open, onClose, editing: opened }: { open: boolean; onClose: () => void; editing: Product | null }) {
  // the item as it stands after a colleague changed it, once asked for
  const [latest, setLatest] = useState<Product | null>(null);
  useEffect(() => setLatest(null), [opened]);
  const editing = latest ?? opened;
  const { create, update } = useProductMutations();
  const { data: business } = useBusiness();
  const {
    register,
    handleSubmit,
    control,
    watch,
    setValue,
    reset,
    formState: { errors, dirtyFields },
  } = useForm<ProductFormValues>({
    resolver: zodResolver(productSchema),
    values: editing
      ? {
          kind: editing.kind ?? 'product',
          priceKind: editing.priceKind ?? 'fixed',
          priceUnit: editing.priceUnit ?? '',
          ask: editing.ask ?? [],
          name: editing.name,
          description: editing.description,
          category: editing.category,
          price: editing.priceKind === 'quote' ? '' : paiseToRupees(editing.price),
          resellerPrice: editing.resellerPrice ? paiseToRupees(editing.resellerPrice) : '',
          comparePrice: editing.comparePrice ? paiseToRupees(editing.comparePrice) : '',
          sku: editing.sku,
          images: editing.images ?? [],
          inStock: editing.inStock,
          trending: editing.trending,
          stockQty: qtyText(editing.stockQty),
          details: editing.details ?? [],
          sizeChart: editing.sizeChart ?? '',
          hsn: editing.hsn ?? '',
          gstRate: editing.gstRate >= 0 ? String(editing.gstRate) : '',
          mrp: editing.mrp ? paiseToRupees(editing.mrp) : '',
          originCountry: editing.originCountry ?? '',
          manufacturer: editing.manufacturer ?? '',
        }
      : {
          // a business that only offers services starts every new item as one
          kind: business?.sells === 'services' ? 'service' : 'product',
          priceKind: 'fixed',
          priceUnit: '',
          ask: [],
          name: '',
          description: '',
          category: '',
          price: '',
          resellerPrice: '',
          comparePrice: '',
          sku: '',
          images: [],
          inStock: true,
          trending: false,
          stockQty: '',
          details: [],
          sizeChart: '',
          hsn: '',
          gstRate: '',
          mrp: '',
          originCountry: '',
          manufacturer: '',
        },
  });
  const details = useFieldArray({ control, name: 'details' });
  const ask = useFieldArray({ control, name: 'ask' });
  const kind = watch('kind');
  const priceKind = watch('priceKind');
  const isService = kind === 'service';
  const noun = isService ? 'service' : 'product';
  const images = watch('images');
  const inStock = watch('inStock');
  const trending = watch('trending');
  const sizeChart = watch('sizeChart');
  const [uploadingChart, setUploadingChart] = useState(false);
  // photos on their way: saving now would leave them out
  const [uploads, setUploads] = useState(0);
  const onBusy = (busy: boolean) => setUploads((n) => n + (busy ? 1 : -1));
  const [options, setOptions] = useState<OptionsState>(emptyOptions);
  const [optionsError, setOptionsError] = useState<string | null>(null);

  // like the fields, options typed and not saved survive a stray tap outside
  useEffect(() => {
    setOptions(optionsFrom(editing));
    setOptionsError(null);
  }, [editing]);

  const onChart = async (file: File) => {
    setUploadingChart(true);
    try {
      setValue('sizeChart', await uploadFile(file), { shouldDirty: true });
    } catch (e) {
      toast('error', 'Size chart not uploaded', e instanceof Error ? e.message : undefined);
    } finally {
      setUploadingChart(false);
    }
  };

  const fillFromBusiness = () => {
    if (!business) return;
    const place = [business.address, business.city, business.state, business.pincode].filter(Boolean).join(', ');
    setValue('manufacturer', [business.name, place].filter(Boolean).join(', '), { shouldDirty: true });
  };

  const loadLatest = async () => {
    update.reset();
    try {
      if (editing) setLatest(await get<Product>(`/api/v1/products/${editing.id}`));
    } catch (e) {
      toast('error', 'Could not load it', e instanceof Error ? e.message : undefined);
    }
  };

  const onSubmit = (values: ProductFormValues, over?: boolean) => {
    const optionsProblem = checkOptions(options, !isService && values.mrp ? rupeesToPaise(values.mrp) : null);
    setOptionsError(optionsProblem);
    if (optionsProblem) return;
    const input = toInput(values, editing ? dirtyFields : null, options, editing);
    if (over) {
      input.rev = input.stockWas = undefined;
      input.variants?.forEach((v) => (v.stockWas = undefined));
    }
    const mutation = editing ? update : create;
    const payload = editing ? { id: editing.id, input } : input;
    // both mutations share success/error handling
    (mutation.mutate as (p: unknown, o: object) => void)(payload, {
      onSuccess: () => {
        toast('success', `${isService ? 'Service' : 'Product'} ${editing ? 'updated' : 'added'}`);
        onClose();
        if (!editing) {
          // the next new one starts empty
          reset();
          setOptions(emptyOptions);
        }
      },
      onError: (e: Error) => !isConflict(e) && toast('error', `Could not save the ${noun}`, e.message),
    });
  };

  return (
    <Modal open={open} onClose={onClose} title={`${editing ? 'Edit' : 'Add'} ${noun}`} wide>
      <form onSubmit={handleSubmit((values) => onSubmit(values))} className="grid gap-4 sm:grid-cols-2" noValidate>
        {/* the choice only exists for a business that sells both, or to fix an item listed as the wrong kind */}
        {(business?.sells === 'both' || (editing && (editing.kind === 'service') !== (business?.sells === 'services'))) && (
          <div className="sm:col-span-2">
            <Tabs<ItemKind>
              className="w-fit"
              value={kind}
              onChange={(k) => setValue('kind', k, { shouldDirty: true })}
              tabs={[
                { value: 'product', label: 'Product' },
                { value: 'service', label: 'Service' },
              ]}
            />
            <p className="mt-1.5 text-xs text-low">
              {isService
                ? 'Something you do: a trip, an event, a repair, a class. Buyers enquire, and you follow up.'
                : 'Something you pack and send. Buyers order and pay at checkout.'}
            </p>
          </div>
        )}
        <div className="sm:col-span-2">
          <Field
            label="Name"
            error={errors.name?.message}
            hint={isService ? 'Like: Bridal makeup, Home cleaning, Guitar class' : 'Like: Cotton kurti, Chocolate cake, Silver earrings'}
          >
            <Input placeholder={isService ? 'Name of your service' : 'Name of your product'} {...register('name')} />
          </Field>
        </div>
        <div className="sm:col-span-2">
          <Field label="Description" optional>
            <Textarea rows={3} {...register('description')} />
          </Field>
        </div>
        <Field label="Category" optional hint="Helps buyers filter your store" error={errors.category?.message}>
          <Input placeholder={isService ? 'Like Classes or Repairs' : 'Like Tops, Cakes or Earrings'} {...register('category')} />
        </Field>
        {isService ? (
          <Field label="How is it priced?">
            <Select {...register('priceKind')}>
              {priceKinds.map((k) => (
                <option key={k.value} value={k.value}>
                  {k.label}
                </option>
              ))}
            </Select>
          </Field>
        ) : (
          <Field label="Item code" optional>
            <Input {...register('sku')} />
          </Field>
        )}
        {isService && priceKind === 'quote' ? (
          <p className="rounded-xl bg-[rgb(var(--field)/0.04)] p-3.5 text-[13px] leading-relaxed text-mid hairline sm:col-span-2">
            No price is shown. The assistant tells buyers you will share it, takes their details, and you send your quote from Enquiries.
          </p>
        ) : (
          <>
            <Field label={isService && priceKind === 'from' ? 'Starting price (₹)' : 'Price (₹)'} error={errors.price?.message}>
              <Input inputMode="decimal" placeholder={isService ? '2500' : '1499'} {...register('price')} />
            </Field>
            {isService ? (
              <div>
                <Field label="Per" optional hint="Shown next to the price" error={errors.priceUnit?.message}>
                  <Input list="price-units" maxLength={30} placeholder="per person" {...register('priceUnit')} />
                </Field>
                <datalist id="price-units">
                  {['per person', 'per day', 'per hour', 'per night', 'per session', 'per km', 'per event'].map((u) => (
                    <option key={u} value={u} />
                  ))}
                </datalist>
              </div>
            ) : (
              <div className="grid grid-cols-2 gap-4">
                <Field label="Reseller ₹" optional hint="Lower price for resellers" error={errors.resellerPrice?.message}>
                  <Input inputMode="decimal" {...register('resellerPrice')} />
                </Field>
                <Field label="Old price ₹" optional hint="Shown crossed out" error={errors.comparePrice?.message}>
                  <Input inputMode="decimal" {...register('comparePrice')} />
                </Field>
              </div>
            )}
          </>
        )}

        <div className="sm:col-span-2">
          <p className="mb-1.5 text-sm font-medium text-hi">
            Images<span className="ml-1.5 text-xs font-normal text-low">Optional</span>
          </p>
          <FileDropzone images={images} max={MAX_PHOTOS} onBusy={onBusy} onChange={(imgs) => setValue('images', imgs, { shouldDirty: true })} />
        </div>

        <OptionsEditor
          state={options}
          onChange={(next) => {
            setOptions(next);
            if (optionsError) setOptionsError(null);
          }}
          gallery={images}
          onGallery={(imgs) => setValue('images', imgs, { shouldDirty: true })}
          onBusy={onBusy}
          maxGallery={MAX_PHOTOS}
          basePrice={watch('price')}
          error={optionsError}
        />

        <div className="grid gap-4 sm:col-span-2 sm:grid-cols-[auto_1fr] sm:items-end">
          <div className="flex items-center gap-6 sm:pb-2.5">
            <span className="flex items-center gap-2.5 text-sm text-hi">
              <Switch
                checked={inStock}
                onChange={(v) => setValue('inStock', v, { shouldDirty: true })}
                label={isService ? 'Taking bookings' : 'In stock'}
              />
              {isService ? 'Taking bookings' : 'In stock'}
            </span>
            <span className="flex items-center gap-2.5 text-sm text-hi">
              <Switch checked={trending} onChange={(v) => setValue('trending', v, { shouldDirty: true })} label="Show in Trending" />
              Show in Trending
            </span>
          </div>
          {!isService && (
            <Field
              label={options.rows.length ? 'Shared pieces in stock' : 'Pieces in stock'}
              optional
              error={errors.stockQty?.message}
              hint={
                options.rows.length
                  ? 'Used by versions with no pieces of their own. Leave empty if you don\'t count.'
                  : 'Orders reduce it and it shows sold out at 0. Leave empty if you don\'t count.'
              }
            >
              <Input
                inputMode="numeric"
                placeholder="Not counted"
                className="sm:max-w-48"
                {...register('stockQty', {
                  // a new count decides it: 0 is sold out, anything else is back on sale
                  onChange: (e: { target: { value: string } }) => e.target.value !== '' && setValue('inStock', Number(e.target.value) > 0, { shouldDirty: true }),
                })}
              />
            </Field>
          )}
        </div>

        {/* what the assistant finds out before it hands you the enquiry */}
        {isService && (
          <div className="sm:col-span-2">
            <div className="mb-2 flex items-center justify-between gap-3">
              <p className="text-sm font-medium text-hi">
                Ask before handing over<span className="ml-1.5 text-xs font-normal text-low">Optional</span>
              </p>
              {ask.fields.length < MAX_QUESTIONS && (
                <Button type="button" variant="ghost" size="sm" icon={<Plus className="size-4" />} onClick={() => ask.append({ label: '', required: true })}>
                  Add question
                </Button>
              )}
            </div>
            <p className="text-xs leading-relaxed text-low">
              The assistant collects these in the chat, then their name and number, and sends you the enquiry. Turn off "must ask" for a detail it should note only if the buyer mentions it.
            </p>
            {ask.fields.length === 0 ? (
              <div className="mt-3 flex flex-wrap items-center gap-2">
                <span className="text-xs text-mid">Start with:</span>
                {askPresets.map((p) => (
                  <button
                    key={p.name}
                    type="button"
                    onClick={() => ask.replace(p.labels.map((label) => ({ label, required: true })))}
                    className="inline-flex min-h-10 items-center rounded-full px-3.5 text-xs font-medium text-mid neu transition-colors duration-micro hover:text-hi sm:min-h-8"
                  >
                    {p.name}
                  </button>
                ))}
              </div>
            ) : (
              <div className="mt-3 flex flex-col gap-2">
                {ask.fields.map((f, i) => (
                  <div key={f.id} className="grid grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-2">
                    <Input placeholder="Like Date or Place" aria-label={`Question ${i + 1}`} maxLength={60} {...register(`ask.${i}.label`)} />
                    <span className="flex items-center gap-2 text-xs text-mid">
                      <Switch
                        checked={watch(`ask.${i}.required`)}
                        onChange={(v) => setValue(`ask.${i}.required`, v, { shouldDirty: true })}
                        label={`Must ask question ${i + 1}`}
                      />
                      <span className="max-sm:sr-only">Must ask</span>
                    </span>
                    <IconButton label="Remove question" onClick={() => ask.remove(i)}>
                      <Trash2 className="size-4" />
                    </IconButton>
                  </div>
                ))}
              </div>
            )}
            {errors.ask?.root?.message && <p className="mt-1.5 text-xs text-danger-ink">{errors.ask.root.message}</p>}
          </div>
        )}

        {/* what buyers ask before they buy; the assistant quotes these too */}
        <div className="sm:col-span-2">
          <div className="mb-2 flex items-center justify-between">
            <p className="text-sm font-medium text-hi">
              Details<span className="ml-1.5 text-xs font-normal text-low">Optional</span>
            </p>
            {details.fields.length < 20 && (
              <Button type="button" variant="ghost" size="sm" icon={<Plus className="size-4" />} onClick={() => details.append({ label: '', value: '' })}>
                Add detail
              </Button>
            )}
          </div>
          {details.fields.length === 0 ? (
            <p className="text-xs text-low">
              {isService
                ? 'Duration, what is included, what is not, where it happens. Buyers see them on the page and the assistant answers from them.'
                : 'Material, size, weight, how to use or care for it, what is in the box. Buyers see them on the product page.'}
            </p>
          ) : (
            <div className="flex flex-col gap-2">
              {details.fields.map((f, i) => (
                <div key={f.id} className="grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)_auto] items-center gap-2">
                  <Input placeholder={isService ? 'Duration' : 'Material'} aria-label="Detail label" maxLength={40} {...register(`details.${i}.label`)} />
                  <Input
                    placeholder={isService ? '2 hours' : 'Pure cotton'}
                    aria-label="Detail value"
                    maxLength={300}
                    {...register(`details.${i}.value`)}
                  />
                  <IconButton label="Remove detail" onClick={() => details.remove(i)}>
                    <Trash2 className="size-4" />
                  </IconButton>
                </div>
              ))}
            </div>
          )}
        </div>

        {!isService && (
        <>
        <div className="flex flex-col gap-1.5 sm:col-span-2">
          <p className="text-sm font-medium text-hi">
            Size chart<span className="ml-1.5 text-xs font-normal text-low">Optional</span>
          </p>
          {sizeChart ? (
            <div className="flex items-center gap-3">
              <img src={sizeChart} alt="Size chart" className="h-20 w-28 rounded-md object-cover hairline" />
              <Button type="button" variant="ghost" size="sm" icon={<X className="size-4" />} onClick={() => setValue('sizeChart', '', { shouldDirty: true })}>
                Remove
              </Button>
            </div>
          ) : (
            <label className="relative inline-flex w-fit cursor-pointer items-center gap-2 rounded-full px-4 py-2 text-[13px] font-medium text-jade-ink neu">
              <ImagePlus className="size-4" /> {uploadingChart ? 'Uploading…' : 'Upload a size chart image'}
              <input
                type="file"
                accept="image/*"
                className="sr-only"
                disabled={uploadingChart}
                onChange={(e) => {
                  const file = e.target.files?.[0];
                  e.target.value = ''; // after a failed try the same photo can be picked again
                  if (file) onChart(file);
                }}
              />
            </label>
          )}
        </div>

        {/* label details: what India's e-commerce and packaged-goods rules ask a listing to show */}
        <div className="border-t pt-4 sm:col-span-2">
          <p className="text-sm font-medium text-hi">
            Label details<span className="ml-1.5 text-xs font-normal text-low">Optional</span>
          </p>
          <p className="mt-0.5 text-xs text-low">What a product label states. Buyers see these on the product page; fill in what applies.</p>
        </div>
        <Field label="MRP (₹)" optional error={errors.mrp?.message} hint="Including all taxes. Your price cannot be more than this.">
          <Input inputMode="decimal" placeholder="1999" {...register('mrp')} />
        </Field>
        <Field label="Country of origin" optional error={errors.originCountry?.message}>
          <Input list="origin-countries" placeholder="India" maxLength={60} {...register('originCountry')} />
        </Field>
        <datalist id="origin-countries">
          {countries.map((c) => (
            <option key={c} value={c} />
          ))}
        </datalist>
        <div className="sm:col-span-2">
          <Field
            label="Made or packed by"
            optional
            error={errors.manufacturer?.message}
            hint="Name and address of the maker, packer or importer"
          >
            <Textarea rows={2} maxLength={300} placeholder="Name, full address and PIN code" {...register('manufacturer')} />
          </Field>
          {business?.address && (
            <Button type="button" variant="ghost" size="sm" className="mt-1.5" icon={<Building2 className="size-4" />} onClick={fillFromBusiness}>
              Use my business address
            </Button>
          )}
        </div>
        </>
        )}

        <Field label={isService ? 'SAC code' : 'HSN code'} optional error={errors.hsn?.message} hint="Printed on GST bills. Ask your CA if you are not sure.">
          <Input inputMode="numeric" maxLength={8} placeholder={isService ? '6 digits' : '4 to 8 digits'} {...register('hsn')} />
        </Field>
        <Field label="GST rate" hint="Store default comes from Settings → GST">
          <Select {...register('gstRate')}>
            <option value="">Store default</option>
            {gstRates.map((r) => (
              <option key={r} value={r}>
                {r}%
              </option>
            ))}
          </Select>
        </Field>

        <div className="flex gap-3 sm:col-span-2">
          <Button type="submit" loading={create.isPending || update.isPending || uploadingChart || uploads > 0}>
            {editing ? 'Save changes' : `Add ${noun}`}
          </Button>
          <Button type="button" variant="ghost" onClick={onClose}>
            Cancel
          </Button>
        </div>
      </form>
      <ConflictDialog
        error={update.error}
        onClose={update.reset}
        onOverwrite={handleSubmit((values) => onSubmit(values, true))}
        onLoadLatest={loadLatest}
      />
    </Modal>
  );
}
