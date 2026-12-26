import { api } from '../api/client';
import { base64UrlBytes } from './format';

export type PushState = 'unsupported' | 'denied' | 'off' | 'on';

async function registration(): Promise<ServiceWorkerRegistration | null> {
  if (!('serviceWorker' in navigator) || !('PushManager' in window) || !('Notification' in window)) return null;
  // Without a registered worker `ready` never resolves (development server).
  if (!(await navigator.serviceWorker.getRegistration())) return null;
  return navigator.serviceWorker.ready;
}

export async function pushState(): Promise<PushState> {
  const reg = await registration();
  if (!reg) return 'unsupported';
  if (await reg.pushManager.getSubscription()) return 'on';
  return Notification.permission === 'denied' ? 'denied' : 'off';
}

/** Returns the resulting state; a refused permission is not an error. */
export async function subscribePush(publicKey: string): Promise<PushState> {
  const reg = await registration();
  if (!reg) return 'unsupported';
  const permission = await Notification.requestPermission();
  if (permission !== 'granted') return permission === 'denied' ? 'denied' : 'off';
  const sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: base64UrlBytes(publicKey) });
  try {
    await api('/push/subscriptions', { method: 'POST', body: { endpoint: sub.endpoint } });
  } catch (e) {
    // Never claim to be subscribed when the server does not know this browser.
    await sub.unsubscribe();
    throw e;
  }
  return 'on';
}

export async function unsubscribePush(): Promise<PushState> {
  const reg = await registration();
  if (!reg) return 'unsupported';
  const sub = await reg.pushManager.getSubscription();
  if (sub) {
    await api('/push/subscriptions', { method: 'DELETE', body: { endpoint: sub.endpoint } });
    await sub.unsubscribe();
  }
  return 'off';
}
