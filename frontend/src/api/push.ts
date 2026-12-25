import { get, post, request } from './http';

// Web Push for the seller's own devices. The service worker (public/sw.js)
// shows the notification; the server only knows each browser's endpoint.

export type PushState = 'unsupported' | 'blocked' | 'off' | 'on';

export const pushSupported = () =>
  typeof window !== 'undefined' && 'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window;

async function registration() {
  return navigator.serviceWorker.register('/sw.js', { scope: '/' });
}

/** This browser's own subscription, if alerts are on here. */
const subscription = async () =>
  (await navigator.serviceWorker?.getRegistration('/'))?.pushManager?.getSubscription();

export async function pushState(): Promise<PushState> {
  if (!pushSupported()) return 'unsupported';
  if (Notification.permission === 'denied') return 'blocked';
  return (await subscription()) ? 'on' : 'off';
}

const fromBase64Url = (s: string) => {
  const b64 = s.replace(/-/g, '+').replace(/_/g, '/').padEnd(Math.ceil(s.length / 4) * 4, '=');
  return Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
};

/** Asks for permission, subscribes this browser and registers it with the server. */
export async function enablePush(): Promise<PushState> {
  if (!pushSupported()) return 'unsupported';
  const permission = await Notification.requestPermission();
  if (permission !== 'granted') return permission === 'denied' ? 'blocked' : 'off';
  const reg = await registration();
  await navigator.serviceWorker.ready;
  const { publicKey } = await get<{ publicKey: string }>('/api/v1/push/key');
  const key = fromBase64Url(publicKey);
  let sub = await reg.pushManager.getSubscription();
  // a subscription made with another server key cannot receive our pushes
  if (sub && sub.options.applicationServerKey) {
    const current = new Uint8Array(sub.options.applicationServerKey);
    if (current.length !== key.length || current.some((b, i) => b !== key[i])) {
      await sub.unsubscribe();
      sub = null;
    }
  }
  sub ??= await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
  await post('/api/v1/push/subscriptions', sub.toJSON());
  return 'on';
}

/** Tells the server alerts are on here. It may not know: another store signed in on
 *  this browser, or "sign out other devices" just cleared every device. */
export async function syncPush() {
  const sub = await subscription();
  if (sub) await post('/api/v1/push/subscriptions', sub.toJSON());
}

export async function disablePush(): Promise<PushState> {
  const sub = await subscription();
  if (sub) {
    await request('/api/v1/push/subscriptions', { method: 'DELETE', body: { endpoint: sub.endpoint } }).catch(() => {});
    await sub.unsubscribe();
  }
  return 'off';
}

export const sendTestPush = () => post<{ sent: number }>('/api/v1/push/test');
