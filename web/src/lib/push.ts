import * as api from './api';

export type PushSupportState =
  | 'loading'
  | 'unsupported'
  | 'ios_install_required'
  | 'insecure'
  | 'denied'
  | 'unsubscribed'
  | 'subscribed';

export function isIOSDevice(): boolean {
  if (typeof navigator === 'undefined') return false;
  if (/iPad|iPhone|iPod/i.test(navigator.userAgent)) return true;
  // iPadOS 13+ reports Macintosh in the UA while exposing touch points.
  return navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1;
}

export const PUSH_STATE_CHANGED_EVENT = 'aptask:push-state-changed';

export function isStandaloneDisplay(): boolean {
  if (typeof window === 'undefined') return false;
  const nav = navigator as Navigator & { standalone?: boolean };
  return (
    window.matchMedia('(display-mode: standalone)').matches ||
    nav.standalone === true
  );
}

function urlBase64ToUint8Array(base64String: string): Uint8Array<ArrayBuffer> {
  const padding = '='.repeat((4 - (base64String.length % 4)) % 4);
  const base64 = (base64String + padding).replace(/-/g, '+').replace(/_/g, '/');
  const raw = window.atob(base64);
  const buffer = new ArrayBuffer(raw.length);
  const output = new Uint8Array(buffer);
  for (let i = 0; i < raw.length; i += 1) {
    output[i] = raw.charCodeAt(i);
  }
  return output;
}

async function getSWRegistration(): Promise<ServiceWorkerRegistration | null> {
  if (!('serviceWorker' in navigator)) return null;
  const existing = await navigator.serviceWorker.getRegistration('/sw.js');
  if (existing) return existing;
  try {
    return await navigator.serviceWorker.register('/sw.js');
  } catch {
    return null;
  }
}

export async function getPushState(): Promise<{
  state: PushSupportState;
  endpoint: string | null;
}> {
  if (typeof window === 'undefined') {
    return { state: 'unsupported', endpoint: null };
  }
  if (!window.isSecureContext) {
    return { state: 'insecure', endpoint: null };
  }
  if (isIOSDevice() && !isStandaloneDisplay() && !('PushManager' in window)) {
    return { state: 'ios_install_required', endpoint: null };
  }
  if (!('serviceWorker' in navigator) || !('PushManager' in window) || !('Notification' in window)) {
    return { state: 'unsupported', endpoint: null };
  }
  if (Notification.permission === 'denied') {
    return { state: 'denied', endpoint: null };
  }

  const reg = await getSWRegistration();
  if (!reg) {
    return { state: 'unsupported', endpoint: null };
  }
  const sub = await reg.pushManager.getSubscription();
  if (sub) {
    return { state: 'subscribed', endpoint: sub.endpoint };
  }
  return { state: 'unsubscribed', endpoint: null };
}

export async function subscribeToPush(): Promise<PushSubscription> {
  if (!window.isSecureContext) {
    throw new Error('HTTPS is required for Web Push notifications.');
  }
  const permission =
    Notification.permission === 'granted'
      ? 'granted'
      : await Notification.requestPermission();
  if (permission !== 'granted') {
    throw new Error('Notification permission was not granted.');
  }

  const { public_key, enabled } = await api.getVapidPublicKey();
  if (!enabled || !public_key) {
    throw new Error('Web Push is not enabled on this server.');
  }

  const reg = await getSWRegistration();
  if (!reg) {
    throw new Error('Service Worker could not be registered.');
  }
  await navigator.serviceWorker.ready;

  let sub = await reg.pushManager.getSubscription();
  if (!sub) {
    sub = await reg.pushManager.subscribe({
      userVisibleOnly: true,
      applicationServerKey: urlBase64ToUint8Array(public_key),
    });
  }

  const json = sub.toJSON();
  if (!json.endpoint || !json.keys?.p256dh || !json.keys?.auth) {
    throw new Error('Browser returned an incomplete push subscription.');
  }

  await api.savePushSubscription({
    endpoint: json.endpoint,
    keys: {
      p256dh: json.keys.p256dh,
      auth: json.keys.auth,
    },
    user_agent: navigator.userAgent,
  });

  window.dispatchEvent(new Event(PUSH_STATE_CHANGED_EVENT));
  return sub;
}

export async function unsubscribeFromPush(): Promise<void> {
  const reg = await getSWRegistration();
  if (!reg) return;
  const sub = await reg.pushManager.getSubscription();
  if (!sub) return;
  const endpoint = sub.endpoint;
  try {
    await api.deletePushSubscription(endpoint);
  } catch {
    // Proceed with browser-side unsubscribe even if server already pruned it.
  }
  await sub.unsubscribe().catch(() => {});
  window.dispatchEvent(new Event(PUSH_STATE_CHANGED_EVENT));
}

export async function syncExistingPushSubscription(): Promise<void> {
  if (
    typeof window === 'undefined' ||
    !window.isSecureContext ||
    !('serviceWorker' in navigator) ||
    !('PushManager' in window) ||
    !('Notification' in window) ||
    Notification.permission !== 'granted'
  ) {
    return;
  }
  const reg = await getSWRegistration();
  if (!reg) return;
  const sub = await reg.pushManager.getSubscription();
  if (!sub) return;
  const json = sub.toJSON();
  if (!json.endpoint || !json.keys?.p256dh || !json.keys?.auth) return;
  await api
    .savePushSubscription({
      endpoint: json.endpoint,
      keys: { p256dh: json.keys.p256dh, auth: json.keys.auth },
      user_agent: navigator.userAgent,
    })
    .catch(() => {});
}

export async function detachCurrentPushOnLogout(): Promise<void> {
  if (
    typeof window === 'undefined' ||
    !('serviceWorker' in navigator) ||
    !('PushManager' in window)
  ) {
    return;
  }
  const reg = await navigator.serviceWorker.getRegistration('/sw.js').catch(() => null);
  const sub = await reg?.pushManager.getSubscription().catch(() => null);
  if (sub?.endpoint) {
    await api.deletePushSubscription(sub.endpoint).catch(() => {});
  }
}
