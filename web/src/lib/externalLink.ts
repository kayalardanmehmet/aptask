import { isIOSDevice, isStandaloneDisplay } from './push';

export interface ExternalLinkProps {
  href: string;
  target?: '_blank';
  rel?: string;
}

/**
 * Returns anchor props for opening an external HTTP(S) URL.
 *
 * Inside an iOS Home Screen standalone PWA, standard `target="_blank"` HTTPS links
 * open inside an in-app SFSafariViewController sheet. Rewriting to Apple's
 * `x-safari-https://` (or `x-safari-http://`) scheme without `target="_blank"`
 * hands the URL off directly to the Safari app instead.
 *
 * On desktop, Android, and normal mobile browsers, standard `target="_blank"`
 * links are preserved unchanged.
 */
export function getExternalLinkProps(url: string): ExternalLinkProps {
  const trimmed = url.trim();
  if (isIOSDevice() && isStandaloneDisplay()) {
    if (/^https:\/\//i.test(trimmed)) {
      return { href: trimmed.replace(/^https:\/\//i, 'x-safari-https://') };
    }
    if (/^http:\/\//i.test(trimmed)) {
      return { href: trimmed.replace(/^http:\/\//i, 'x-safari-http://') };
    }
  }
  return {
    href: trimmed,
    target: '_blank',
    rel: 'noopener noreferrer',
  };
}
