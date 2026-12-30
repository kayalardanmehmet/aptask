import { useEffect, useState } from 'react';
import { Terminal, Cpu, GitBranch, CheckCircle2, Globe } from 'lucide-react';
import { LOCALES, useI18n } from './i18n';

interface HealthStatus {
  status: string;
  service: string;
  version: string;
}

export default function App() {
  const { locale, setLocale, t } = useI18n();
  const [health, setHealth] = useState<HealthStatus | null>(null);

  useEffect(() => {
    fetch('/api/health')
      .then((res) => (res.ok ? res.json() : null))
      .then((data) => setHealth(data))
      .catch(() => setHealth(null));
  }, []);

  return (
    <div className="min-h-screen bg-zinc-950 text-zinc-100 flex flex-col items-center justify-center p-6">
      <div className="max-w-xl w-full rounded-2xl border border-zinc-800 bg-zinc-900/60 p-6 shadow-xl space-y-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <div className="h-10 w-10 rounded-xl bg-indigo-500/15 border border-indigo-500/30 flex items-center justify-center text-indigo-400">
              <Terminal className="w-5 h-5" />
            </div>
            <div>
              <h1 className="text-xl font-semibold tracking-tight">aptask</h1>
              <p className="text-xs text-zinc-400">{t('appSubtitle')}</p>
            </div>
          </div>

          <div className="flex items-center gap-2">
            <div className="inline-flex items-center rounded-lg border border-zinc-800 bg-zinc-950/80 p-0.5 text-xs">
              <Globe className="w-3.5 h-3.5 text-zinc-500 ml-1.5 mr-1" />
              {LOCALES.map((item) => (
                <button
                  key={item.code}
                  type="button"
                  onClick={() => setLocale(item.code)}
                  className={`px-2 py-0.5 rounded-md font-medium transition-colors cursor-pointer ${
                    locale === item.code
                      ? 'bg-indigo-500/20 text-indigo-300'
                      : 'text-zinc-400 hover:text-zinc-200'
                  }`}
                >
                  {item.label}
                </button>
              ))}
            </div>

            <span
              className={`inline-flex items-center gap-1.5 text-xs px-2.5 py-1 rounded-full border ${
                health?.status === 'ok'
                  ? 'bg-emerald-500/10 text-emerald-400 border-emerald-500/30'
                  : 'bg-zinc-800 text-zinc-400 border-zinc-700'
              }`}
            >
              <CheckCircle2 className="w-3.5 h-3.5" />
              {health ? t('apiOnline', { version: health.version }) : t('apiOffline')}
            </span>
          </div>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 text-sm">
          <div className="rounded-xl border border-zinc-800/80 bg-zinc-950/60 p-3.5 space-y-1">
            <div className="flex items-center gap-2 text-zinc-300 font-medium">
              <Cpu className="w-4 h-4 text-indigo-400" />
              {t('runnersTitle')}
            </div>
            <p className="text-xs text-zinc-400">{t('runnersDesc')}</p>
          </div>
          <div className="rounded-xl border border-zinc-800/80 bg-zinc-950/60 p-3.5 space-y-1">
            <div className="flex items-center gap-2 text-zinc-300 font-medium">
              <GitBranch className="w-4 h-4 text-indigo-400" />
              {t('worktreeTitle')}
            </div>
            <p className="text-xs text-zinc-400">{t('worktreeDesc')}</p>
          </div>
        </div>
      </div>
    </div>
  );
}
