import { useState } from 'react';
import { Link } from 'react-router-dom';
import { AlertTriangle, FileUp, Flame, Package, Pencil, Plus, Search, Share2, Trash2 } from 'lucide-react';
import type { Product } from '@/api/types';
import { useLowStock, useProductMutations, useProducts } from '@/api/products';
import { useBusiness } from '@/api/business';
import { useAccess } from '@/api/team';
import { toast } from '@/store/ui';
import { PageHeader } from '../shell/PageHeader';
import { ShareActions, productUrl } from '../shell/ShareActions';
import { ProductForm } from './ProductForm';
import { isPlainList } from '@/lib/options';
import { catalogWords, priceParts, takesEnquiries } from '@/lib/catalog';
import { BulkImportModal } from './BulkImportModal';
import { OffersPanel } from './OffersPanel';
import { Button, IconButton } from '@/ui/Button';
import { buttonLink } from '@/ui/buttonLink';
import { Input } from '@/ui/Input';
import { MoneyText } from '@/ui/MoneyText';
import { Switch } from '@/ui/Switch';
import { Badge } from '@/ui/Badge';
import { Skeleton } from '@/ui/Skeleton';
import { EmptyState } from '@/ui/EmptyState';
import { NoPhoto } from '@/ui/NoPhoto';
import { Modal } from '@/ui/Modal';
import { useIsMobile } from '@/hooks/useMediaQuery';
import { cn } from '@/lib/cn';

function ProductCard({
  product,
  businessCode,
  onEdit,
  onDelete,
}: {
  product: Product;
  businessCode?: string;
  onEdit: () => void;
  onDelete: () => void;
}) {
  const { setStock, setTrending } = useProductMutations();
  const [shareOpen, setShareOpen] = useState(false);
  const mobile = useIsMobile();
  const isService = product.kind === 'service';
  const price = priceParts(product);
  return (
    <article className="panel group relative overflow-hidden rounded-xl transition-[transform,box-shadow] duration-std ease-enter [@media(hover:hover)]:hover:-translate-y-0.5 [@media(hover:hover)]:hover:shadow-raised">
      <div className="relative aspect-[4/3] overflow-hidden bg-surface-2">
        {product.images[0] ? (
          <img src={product.images[0]} alt={product.name} loading="lazy" className="size-full object-cover transition-transform duration-expr ease-enter [@media(hover:hover)]:group-hover:scale-[1.03]" />
        ) : (
          <NoPhoto name={product.name} />
        )}
        {product.trending && (
          // the plate under the badge keeps its tint readable over a dark photo
          <span className="absolute left-2.5 top-2.5 flex rounded-full bg-[rgb(var(--surface)/0.85)] backdrop-blur-md">
            <Badge tone="gold">
              <Flame className="size-3" /> Trending
            </Badge>
          </span>
        )}
        {!product.inStock && (
          <span className="absolute inset-x-2.5 bottom-2.5 rounded-full bg-ink-950/70 py-1.5 text-center text-xs font-semibold text-white backdrop-blur-md">
            {isService ? 'Not taking bookings' : 'Out of stock'}
          </span>
        )}
      </div>
      {/* on a phone the card is half the screen: the actions sit under the photo, not on it */}
      <div className="flex justify-around border-b md:absolute md:right-2 md:top-2 md:justify-start md:gap-1 md:border-b-0 md:transition-opacity md:duration-micro md:[@media(hover:hover)]:opacity-0 md:[@media(hover:hover)]:focus-within:opacity-100 md:[@media(hover:hover)]:group-hover:opacity-100">
        {businessCode && (
          <IconButton label={`Share ${product.name}`} className={mobile ? 'text-mid' : 'glass-nav text-hi'} onClick={() => setShareOpen((v) => !v)}>
            <Share2 className="size-4" />
          </IconButton>
        )}
        <IconButton label={`Edit ${product.name}`} className={mobile ? 'text-mid' : 'glass-nav text-hi'} onClick={onEdit}>
          <Pencil className="size-4" />
        </IconButton>
        <IconButton label={`Delete ${product.name}`} className={mobile ? 'text-danger-ink' : 'glass-nav text-danger-ink'} onClick={onDelete}>
          <Trash2 className="size-4" />
        </IconButton>
      </div>
      <div className="p-3 sm:p-3.5">
        <p className="truncate text-[14px] font-semibold tracking-snug text-hi">{product.name}</p>
        <p className="mt-0.5 flex flex-wrap items-baseline gap-x-2 text-sm">
          {isService ? (
            <span className="min-w-0 truncate font-semibold text-hi">
              {price.prefix} <span className="tnum">{price.amount}</span> <span className="font-normal text-low">{price.unit}</span>
            </span>
          ) : (
            <MoneyText paise={product.price} className="font-semibold text-hi" />
          )}
          {!isService && Math.max(product.mrp, product.comparePrice) > product.price && (
            <MoneyText paise={product.mrp > 0 ? product.mrp : product.comparePrice} strike className="text-xs" />
          )}
          {product.resellerPrice > 0 && (
            <span className="ml-auto text-xs text-low">
              reseller <MoneyText paise={product.resellerPrice} className="text-xs" />
            </span>
          )}
        </p>
        <p className="mt-0.5 truncate text-xs text-low">
          {[
            isService && 'Service',
            product.category,
            product.variants.length > 0 &&
              (isPlainList(product.options)
                ? `${product.variants.length} options`
                : `${product.options.map((o) => o.name).join(' × ')}, ${product.variants.length} versions`),
          ]
            .filter(Boolean)
            .join(', ')}
        </p>
        <div className="mt-3 flex flex-wrap items-center justify-between gap-2 border-t pt-3">
          <span className="flex items-center gap-2 text-xs text-mid">
            <Switch
              checked={product.inStock}
              label={`${isService ? 'Bookings' : 'Stock'} for ${product.name}`}
              onChange={(inStock) =>
                setStock.mutate({ id: product.id, inStock }, { onError: (e) => toast('error', 'Not switched', e.message) })
              }
            />
            {isService ? 'Open' : 'Stock'}
          </span>
          <span className="flex items-center gap-2 text-xs text-mid">
            <Switch
              checked={product.trending}
              label={`Trending for ${product.name}`}
              onChange={(trending) =>
                setTrending.mutate({ id: product.id, trending }, { onError: (e) => toast('error', 'Not switched', e.message) })
              }
            />
            Trend
          </span>
        </div>
        {shareOpen && businessCode && (
          <div className="mt-3 flex items-center justify-between gap-2 border-t pt-3">
            <p className="hidden min-w-0 flex-1 truncate font-mono text-[11px] text-low sm:block">
              {productUrl(businessCode, product.id)}
            </p>
            <ShareActions url={productUrl(businessCode, product.id)} title={product.name} />
          </div>
        )}
      </div>
    </article>
  );
}

/** Counted stock running out — the seller's cue to restock before the storefront
 *  starts turning buyers away. */
function LowStockStrip({ onEdit }: { onEdit: (product: Product) => void }) {
  const { data: low } = useLowStock();
  if (!low || low.length === 0) return null;
  return (
    <div className="mb-5 flex flex-wrap items-center gap-x-3 gap-y-2 rounded-xl bg-gold-400/10 p-4 shadow-[inset_0_0_0_1px_rgb(var(--gold-400)/0.22)]">
      <span className="flex items-center gap-2 text-sm font-medium text-gold-ink">
        <AlertTriangle className="size-4 shrink-0" aria-hidden />
        Running low
      </span>
      <ul className="flex min-w-0 flex-1 basis-48 flex-wrap gap-x-2 gap-y-1">
        {low.slice(0, 6).map((p) => (
          <li key={p.id}>
            <button
              onClick={() => onEdit(p)}
              className="min-h-9 rounded-full bg-surface px-3 py-1.5 text-xs text-hi shadow-soft transition-colors hover:bg-surface-2"
            >
              {p.name}, <span className="font-semibold tnum text-gold-ink">{p.stockQty} left</span>
            </button>
          </li>
        ))}
        {low.length > 6 && <li className="self-center text-xs text-mid">+{low.length - 6} more</li>}
      </ul>
    </div>
  );
}

export default function ProductsPage() {
  const [search, setSearch] = useState('');
  const [category, setCategory] = useState('');
  const [trendingOnly, setTrendingOnly] = useState(false);
  const [formOpen, setFormOpen] = useState(false);
  const [bulkOpen, setBulkOpen] = useState(false);
  const [editing, setEditing] = useState<Product | null>(null);
  const [deleting, setDeleting] = useState<Product | null>(null);

  // the category is picked here, not asked for, so choosing one keeps the others on offer
  const { data: found, isLoading } = useProducts({ search, trending: trendingOnly });
  const products = category ? found?.filter((p) => p.category === category) : found;
  const filtering = !!search || !!category || trendingOnly;
  const { data: business } = useBusiness();
  const { remove } = useProductMutations();
  const { admin } = useAccess();

  const categories = [...new Set([...(found ?? []).map((p) => p.category), category])].filter(Boolean);
  const words = catalogWords(business?.sells);
  const openNew = () => {
    setEditing(null);
    setFormOpen(true);
  };

  return (
    <>
      <PageHeader
        title={words.title}
        subtitle={products ? `${products.length} ${filtering ? 'found' : 'in catalog'}` : undefined}
        actions={
          <>
            <Button variant="secondary" icon={<FileUp className="size-4" />} onClick={() => setBulkOpen(true)}>
              Bulk import
            </Button>
            <Button icon={<Plus className="size-4" />} onClick={openNew}>
              Add {words.one}
            </Button>
          </>
        }
      />

      {/* a service has no checkout: without a contact its page leaves buyers nothing to tap */}
      {takesEnquiries(business?.sells) && !business?.whatsapp && !business?.instagram && (
        <div className="mb-5 flex flex-wrap items-center gap-x-4 gap-y-3 rounded-xl bg-gold-400/10 p-4 ring-1 ring-inset ring-gold-400/22">
          <p className="min-w-0 flex-1 basis-60 text-sm text-hi">
            Buyers have no way to ask about your services yet. {admin ? 'Add your' : "Ask the owner to add the shop's"} WhatsApp
            number or Instagram handle and every service gets an Ask button.
          </p>
          {admin && (
            <Link to="/app/settings" className={buttonLink('secondary')}>
              Add a contact
            </Link>
          )}
        </div>
      )}

      <div className="mb-5 flex flex-wrap items-center gap-2">
        <div className="relative basis-full sm:basis-auto">
          <Search className="pointer-events-none absolute left-3.5 top-1/2 size-4 -translate-y-1/2 text-low" />
          <Input
            placeholder={`Search ${words.many}`}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            className="h-11 rounded-full pl-10 sm:h-10 sm:w-60"
            aria-label={`Search ${words.many}`}
          />
        </div>
        <button
          onClick={() => setCategory('')}
          className={cn(
            'inline-flex min-h-10 items-center justify-center rounded-full px-3.5 py-1.5 text-xs font-medium transition-colors duration-micro sm:min-h-8',
            category === '' ? 'bg-hi text-bg' : 'neu text-mid hover:text-hi',
          )}
        >
          All
        </button>
        {categories.map((c) => (
          <button
            key={c}
            onClick={() => setCategory(c === category ? '' : c)}
            className={cn(
              'inline-flex min-h-10 items-center justify-center rounded-full px-3.5 py-1.5 text-xs font-medium transition-colors duration-micro sm:min-h-8',
              category === c ? 'bg-hi text-bg' : 'neu text-mid hover:text-hi',
            )}
          >
            {c}
          </button>
        ))}
        <span className="ml-auto flex items-center gap-2 text-xs text-mid">
          <Switch checked={trendingOnly} onChange={setTrendingOnly} label="Trending only" />
          Trending only
        </span>
      </div>

      <LowStockStrip onEdit={(p) => { setEditing(p); setFormOpen(true); }} />

      {isLoading ? (
        <div className="grid grid-cols-2 gap-3 sm:gap-4 lg:grid-cols-3 xl:grid-cols-4">
          {Array.from({ length: 8 }, (_, i) => (
            <div key={i} className="panel overflow-hidden rounded-xl">
              <Skeleton className="aspect-[4/3] rounded-none" />
              <div className="space-y-2 p-3.5">
                <Skeleton className="h-3.5 w-3/4 rounded-full" />
                <Skeleton className="h-3 w-1/3 rounded-full" />
              </div>
            </div>
          ))}
        </div>
      ) : products && products.length > 0 ? (
        <div className="grid grid-cols-2 gap-3 sm:gap-4 lg:grid-cols-3 xl:grid-cols-4">
          {products.map((p) => (
            <ProductCard
              key={p.id}
              product={p}
              businessCode={business?.code}
              onEdit={() => { setEditing(p); setFormOpen(true); }}
              onDelete={() => setDeleting(p)}
            />
          ))}
        </div>
      ) : (
        <EmptyState
          icon={<Package className="size-5" />}
          title={filtering ? 'Nothing matches' : 'Your catalog is empty'}
          message={
            filtering
              ? 'Try a different search or filter.'
              : business?.sells === 'services'
                ? 'Add your first service with its details. The assistant answers from it, and it shows on your page.'
                : `Add your first ${words.one}. It goes live on your storefront instantly.`
          }
          action={
            <div className="flex flex-wrap justify-center gap-3">
              <Button icon={<Plus className="size-4" />} onClick={openNew}>
                Add {words.one}
              </Button>
              {!filtering && (
                <Button variant="secondary" icon={<FileUp className="size-4" />} onClick={() => setBulkOpen(true)}>
                  Add many from a sheet
                </Button>
              )}
            </div>
          }
        />
      )}

      <div className="mt-8 max-w-2xl">
        <OffersPanel />
      </div>

      <ProductForm open={formOpen} onClose={() => setFormOpen(false)} editing={editing} />
      <BulkImportModal
        open={bulkOpen}
        onClose={() => setBulkOpen(false)}
        sells={business?.sells}
        hasProducts={filtering || !!products?.length}
      />

      <Modal open={!!deleting} onClose={() => setDeleting(null)} title={`Delete ${deleting?.kind === 'service' ? 'service' : 'product'}`}>
        <p className="text-sm text-mid">
          Remove <span className="font-medium text-hi">{deleting?.name}</span> from your catalog? Buyers will
          no longer see it. Existing orders keep their snapshot.
        </p>
        <div className="mt-5 flex gap-3">
          <Button
            variant="danger"
            loading={remove.isPending}
            onClick={() =>
              deleting &&
              remove.mutate(deleting.id, {
                onSuccess: () => {
                  toast('success', 'Removed from your catalog');
                  setDeleting(null);
                },
                onError: (e) => toast('error', 'Delete failed', e.message),
              })
            }
          >
            Delete
          </Button>
          <Button variant="ghost" onClick={() => setDeleting(null)}>
            Keep it
          </Button>
        </div>
      </Modal>
    </>
  );
}
