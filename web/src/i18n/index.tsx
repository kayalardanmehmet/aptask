import { createContext, useContext, useEffect, useState, type ReactNode } from 'react';
import { en, type TranslationDictionary } from './locales/en';
import { tr } from './locales/tr';
import { de } from './locales/de';
import { es } from './locales/es';

export type Locale = 'en' | 'tr' | 'de' | 'es';

export const LOCALES: { code: Locale; label: string }[] = [
  { code: 'en', label: 'EN' },
  { code: 'tr', label: 'TR' },
  { code: 'de', label: 'DE' },
  { code: 'es', label: 'ES' },
];

const dictionaries: Record<Locale, TranslationDictionary> = { en, tr, de, es };
const STORAGE_KEY = 'aptask_locale';

function detectInitialLocale(): Locale {
  const saved = localStorage.getItem(STORAGE_KEY) as Locale | null;
  if (saved && saved in dictionaries) return saved;
  const browserLang = navigator.language.slice(0, 2).toLowerCase() as Locale;
  return browserLang in dictionaries ? browserLang : 'en';
}

interface I18nContextValue {
  locale: Locale;
  setLocale: (locale: Locale) => void;
  t: <K extends keyof TranslationDictionary>(key: K, vars?: Record<string, string>) => string;
}

const I18nContext = createContext<I18nContextValue | null>(null);

export function I18nProvider({ children }: { children: ReactNode }) {
  const [locale, setLocaleState] = useState<Locale>(detectInitialLocale);

  const setLocale = (next: Locale) => {
    setLocaleState(next);
    localStorage.setItem(STORAGE_KEY, next);
  };

  useEffect(() => {
    document.documentElement.lang = locale;
  }, [locale]);

  const t = <K extends keyof TranslationDictionary>(key: K, vars?: Record<string, string>): string => {
    let text = dictionaries[locale][key] || dictionaries.en[key];
    if (vars) {
      for (const [k, v] of Object.entries(vars)) {
        text = text.replace(`{${k}}`, v);
      }
    }
    return text;
  };

  return <I18nContext.Provider value={{ locale, setLocale, t }}>{children}</I18nContext.Provider>;
}

export function useI18n() {
  const ctx = useContext(I18nContext);
  if (!ctx) throw new Error('useI18n must be used inside I18nProvider');
  return ctx;
}
