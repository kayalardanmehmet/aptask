import { useState, type FormEvent } from 'react';
import { AlertCircle, Monitor, Moon, Sun } from 'lucide-react';
import { LOCALES, useI18n } from '../i18n';
import { useTheme } from '../theme';
import { useAppStore } from '../store/AppStore';
import { ApiError } from '../lib/api';
import { BrandMark } from './ui/Badges';

export function LoginView() {
  const { locale, setLocale, t } = useI18n();
  const { preference, cycleTheme } = useTheme();
  const { signIn } = useAppStore();

  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setSubmitting(true);
    try {
      await signIn(email.trim(), password);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        setError(t('invalidCredentials'));
      } else if (err instanceof Error) {
        setError(err.message);
      } else {
        setError(t('unknownError'));
      }
    } finally {
      setSubmitting(false);
    }
  };

  const themeIcon =
    preference === 'light' ? (
      <Sun className="w-4 h-4" />
    ) : preference === 'dark' ? (
      <Moon className="w-4 h-4" />
    ) : (
      <Monitor className="w-4 h-4" />
    );

  const themeLabel =
    preference === 'light' ? t('themeLight') : preference === 'dark' ? t('themeDark') : t('themeSystem');

  return (
    <div
      className="min-h-screen flex flex-col justify-between p-4 sm:p-6"
      style={{
        backgroundColor: 'var(--bg-canvas)',
        paddingTop: 'max(1rem, env(safe-area-inset-top))',
        paddingBottom: 'max(1rem, env(safe-area-inset-bottom))',
      }}
    >
      {/* Top utility row */}
      <div className="flex items-center justify-end gap-2">
        <div
          className="inline-flex items-center rounded-lg border p-0.5 text-xs"
          style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
        >
          {LOCALES.map((item) => (
            <button
              key={item.code}
              type="button"
              onClick={() => setLocale(item.code)}
              className="px-2 py-1 rounded-md font-medium transition-colors"
              style={
                locale === item.code
                  ? { backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }
                  : { color: 'var(--text-muted)' }
              }
            >
              {item.label}
            </button>
          ))}
        </div>

        <button
          type="button"
          onClick={cycleTheme}
          title={themeLabel}
          aria-label={themeLabel}
          className="inline-flex items-center justify-center w-8 h-8 rounded-lg border transition-colors"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-subtle)',
            color: 'var(--text-secondary)',
          }}
        >
          {themeIcon}
        </button>
      </div>

      {/* Centered login panel */}
      <main className="w-full max-w-sm mx-auto my-auto py-8">
        <div className="flex items-center gap-3 mb-7">
          <BrandMark size={36} />
          <div>
            <div className="text-lg font-semibold tracking-tight leading-tight">aptask</div>
            <div className="text-xs" style={{ color: 'var(--text-muted)' }}>
              {t('appSubtitle')}
            </div>
          </div>
        </div>

        <div
          className="rounded-2xl border p-6"
          style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
        >
          <h1 className="text-lg font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
            {t('loginTitle')}
          </h1>
          <p className="mt-1 text-sm leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
            {t('loginSubtitle')}
          </p>

          {error && (
            <div
              role="alert"
              className="mt-4 flex items-start gap-2 rounded-xl border px-3 py-2.5 text-sm"
              style={{
                backgroundColor: 'var(--status-danger-bg)',
                borderColor: 'var(--status-danger-border)',
                color: 'var(--status-danger-text)',
              }}
            >
              <AlertCircle className="w-4 h-4 shrink-0 mt-0.5" />
              <span>{error}</span>
            </div>
          )}

          <form onSubmit={handleSubmit} className="mt-5 space-y-4">
            <div>
              <label
                htmlFor="login-email"
                className="block text-xs font-medium mb-1.5"
                style={{ color: 'var(--text-secondary)' }}
              >
                {t('emailLabel')}
              </label>
              <input
                id="login-email"
                type="email"
                required
                autoFocus
                autoComplete="email"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                placeholder={t('emailPlaceholder')}
                className="w-full rounded-xl border px-3 py-2.5 text-sm transition-colors"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-subtle)',
                  color: 'var(--text-primary)',
                }}
              />
            </div>

            <div>
              <label
                htmlFor="login-password"
                className="block text-xs font-medium mb-1.5"
                style={{ color: 'var(--text-secondary)' }}
              >
                {t('passwordLabel')}
              </label>
              <input
                id="login-password"
                type="password"
                required
                autoComplete="current-password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder={t('passwordPlaceholder')}
                className="w-full rounded-xl border px-3 py-2.5 text-sm transition-colors"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-subtle)',
                  color: 'var(--text-primary)',
                }}
              />
            </div>

            <button
              type="submit"
              disabled={submitting || !email.trim() || !password}
              className="w-full rounded-xl px-4 py-2.5 text-sm font-medium transition-opacity disabled:opacity-50"
              style={{
                backgroundColor: 'var(--accent)',
                color: 'var(--accent-fg)',
              }}
            >
              {submitting ? t('signingIn') : t('signInButton')}
            </button>
          </form>
        </div>

        <p className="mt-4 text-center text-xs leading-relaxed" style={{ color: 'var(--text-muted)' }}>
          {t('closedTeamNotice')}
        </p>
      </main>

      <div className="h-4" />
    </div>
  );
}
