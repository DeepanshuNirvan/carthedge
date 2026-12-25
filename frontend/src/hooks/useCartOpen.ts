import { useLocation, useNavigate } from 'react-router-dom';

/** The open cart is a step in the browser's history, so the phone's Back button
 *  closes it instead of leaving the shop. */
export function useCartOpen() {
  const navigate = useNavigate();
  const { pathname, search, state } = useLocation();
  const open = state?.cart === true;
  const setOpen = (next: boolean) => {
    if (next === open) return;
    if (next) navigate(pathname + search, { state: { cart: true } });
    else navigate(-1);
  };
  return [open, setOpen] as const;
}
