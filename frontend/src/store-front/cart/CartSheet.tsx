import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { Minus, Plus, ShoppingBag, Trash2 } from 'lucide-react';
import type { StoreBusiness } from '@/api/types';
import { ApiError } from '@/api/http';
import { useCartPrices } from '@/api/storefront';
import { cartTotal, useCart, useCartItems } from '@/store/cart';
import { shippingFor } from '@/lib/catalog';
import { Sheet } from '@/ui/Modal';
import { Button, IconButton } from '@/ui/Button';
import { MoneyText } from '@/ui/MoneyText';
import { EmptyState } from '@/ui/EmptyState';
import { NoPhoto } from '@/ui/NoPhoto';
import { CheckoutFlow } from '../checkout/CheckoutFlow';

export function CartSheet({
  open,
  onClose,
  businessCode,
  business,
}: {
  open: boolean;
  onClose: () => void;
  businessCode: string;
  business: StoreBusiness;
}) {
  const { setQty, remove, clear } = useCart();
  const stored = useCartItems(businessCode);
  const [checkingOut, setCheckingOut] = useState(false);
  const refs = stored.map((i) => ({ productId: i.productId, variantId: i.variantId, qty: i.qty }));
  const { data: today, error } = useCartPrices(businessCode, refs, open && !checkingOut);
  const items = stored.map((i) => ({
    ...i,
    price: today?.lines.find((l) => l.productId === i.productId && l.variantId === i.variantId)?.price ?? i.price,
  }));
  const gone = error instanceof ApiError && error.status === 400 ? error.message : '';
  const subtotal = cartTotal(items);
  const shipping = shippingFor(business, subtotal);

  // however it was closed, it opens again on the items
  useEffect(() => {
    if (!open) setCheckingOut(false);
  }, [open]);

  return (
    <Sheet open={open} onClose={onClose} title={checkingOut ? 'Checkout' : 'Your cart'} side="bottom">
      {checkingOut ? (
        <CheckoutFlow
          ctx={{
            businessCode,
            businessName: business.name,
            items: refs,
            subtotal,
            shippingFee: business.shippingFee,
            codEnabled: business.codEnabled,
            onlinePayment: business.onlinePayment,
          }}
          onDone={clear}
          onBack={() => setCheckingOut(false)}
        />
      ) : items.length === 0 ? (
        <EmptyState
          icon={<ShoppingBag className="size-5" />}
          title="Your cart is empty"
          message="Add something you love. Checkout takes under a minute."
          action={
            <Link to={`/s/${businessCode}`} className="text-sm font-medium text-jade-ink hover:underline">
              Browse products
            </Link>
          }
        />
      ) : (
        <div className="flex flex-col gap-4">
          <ul className="divide-y">
            {items.map((item) => (
              <li key={`${item.productId}:${item.variantId ?? ''}`} className="flex gap-3 py-3">
                <div className="h-20 w-16 shrink-0 overflow-hidden rounded-md bg-surface-2 shadow-soft">
                  {item.image ? (
                    <img src={item.image} alt="" className="size-full object-cover" loading="lazy" />
                  ) : (
                    <NoPhoto name={item.name} size="sm" />
                  )}
                </div>
                <div className="min-w-0 flex-1">
                  <p className="truncate text-sm font-medium text-hi">{item.name}</p>
                  {item.variantName && <p className="text-xs text-low">{item.variantName}</p>}
                  <MoneyText paise={item.price} className="text-sm font-semibold text-hi" />
                </div>
                <div className="flex flex-col items-end justify-between">
                  <IconButton label="Remove item" onClick={() => remove(item.productId, item.variantId)}>
                    <Trash2 className="size-4" />
                  </IconButton>
                  <div className="flex items-center rounded-full neu">
                    <button
                      aria-label="Decrease quantity"
                      onClick={() => setQty(item.productId, item.variantId, item.qty - 1)}
                      className="flex size-10 items-center justify-center text-mid transition-colors hover:text-hi"
                    >
                      <Minus className="size-3.5" />
                    </button>
                    <span className="w-7 text-center text-sm font-semibold tnum">{item.qty}</span>
                    <button
                      aria-label="Increase quantity"
                      onClick={() => setQty(item.productId, item.variantId, item.qty + 1)}
                      className="flex size-10 items-center justify-center text-mid transition-colors hover:text-hi"
                    >
                      <Plus className="size-3.5" />
                    </button>
                  </div>
                </div>
              </li>
            ))}
          </ul>

          <dl className="flex flex-col gap-1.5 rounded-lg bg-[rgb(var(--field)/0.05)] p-4 text-sm hairline">
            <div className="flex justify-between text-mid">
              <dt>Subtotal</dt>
              <dd><MoneyText paise={subtotal} /></dd>
            </div>
            <div className="flex justify-between text-mid">
              <dt>Shipping</dt>
              <dd>{shipping > 0 ? <MoneyText paise={shipping} /> : 'Free'}</dd>
            </div>
            <div className="flex justify-between border-t pt-2 font-semibold text-hi">
              <dt>Total</dt>
              <dd><MoneyText paise={subtotal + shipping} /></dd>
            </div>
          </dl>

          {gone && (
            <p role="alert" className="text-sm text-danger-ink">
              {gone}. Remove it to check out.
            </p>
          )}
          <Button size="lg" disabled={!!gone} onClick={() => setCheckingOut(true)}>
            Checkout
          </Button>
        </div>
      )}
    </Sheet>
  );
}
