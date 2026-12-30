import { useState, type FormEvent } from 'react';
import { Shield, UserPlus, X } from 'lucide-react';
import * as api from '../lib/api';
import { formatDateTime, useI18n } from '../i18n';
import { useAppStore } from '../store/AppStore';
import type { UserRole } from '../types/api';
import { ConfirmInline } from './ui/ConfirmInline';

function getInitials(name: string): string {
  const parts = name.trim().split(/\s+/).filter(Boolean);
  if (parts.length === 0) return '?';
  if (parts.length === 1) return parts[0].slice(0, 2).toUpperCase();
  return (parts[0][0] + parts[parts.length - 1][0]).toUpperCase();
}

export function TeamView() {
  const { locale, t } = useI18n();
  const { user: currentUser, users, refreshUsers, pushToast } = useAppStore();

  const isAdmin = currentUser?.role === 'admin';
  const [showAdd, setShowAdd] = useState(false);
  const [name, setName] = useState('');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [role, setRole] = useState<UserRole>('member');
  const [creating, setCreating] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const handleAddMember = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setCreating(true);
    try {
      const created = await api.createUser({
        name: name.trim(),
        email: email.trim(),
        password,
        role,
      });
      await refreshUsers();
      pushToast(t('memberCreatedToast', { name: created.name }), 'success');
      setShowAdd(false);
      setName('');
      setEmail('');
      setPassword('');
      setRole('member');
    } catch (err) {
      setError(err instanceof Error ? err.message : t('unknownError'));
    } finally {
      setCreating(false);
    }
  };

  const handleRemoveMember = async (id: string, memberName: string) => {
    try {
      await api.deleteUser(id);
      await refreshUsers();
      pushToast(t('memberDeletedToast', { name: memberName }), 'info');
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    }
  };

  return (
    <div className="max-w-4xl mx-auto px-4 sm:px-6 py-6 pb-24 lg:pb-12 space-y-6">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">{t('teamTitle')}</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--text-secondary)' }}>
            {t('teamSubtitle')}
          </p>
        </div>

        {isAdmin && (
          <button
            type="button"
            onClick={() => setShowAdd(true)}
            className="inline-flex items-center gap-1.5 rounded-xl px-4 py-2 text-sm font-medium"
            style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
          >
            <UserPlus className="w-4 h-4" />
            <span>{t('addMemberButton')}</span>
          </button>
        )}
      </div>

      {!isAdmin && (
        <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
          {t('adminOnlyHint')}
        </p>
      )}

      <div
        className="rounded-2xl border divide-y overflow-hidden"
        style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
      >
        {users.map((member) => {
          const isSelf = member.id === currentUser?.id;
          return (
            <div
              key={member.id}
              className="px-4 sm:px-5 py-3.5 flex flex-wrap items-center justify-between gap-3"
              style={{ borderColor: 'var(--border-subtle)' }}
            >
              <div className="flex items-center gap-3 min-w-0">
                <div
                  className="w-9 h-9 rounded-full flex items-center justify-center text-xs font-semibold shrink-0"
                  style={{
                    backgroundColor: member.role === 'admin' ? 'var(--accent-soft)' : 'var(--bg-subtle)',
                    color: member.role === 'admin' ? 'var(--accent-text)' : 'var(--text-secondary)',
                  }}
                >
                  {getInitials(member.name)}
                </div>
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-sm font-medium truncate">{member.name}</span>
                    {isSelf && (
                      <span
                        className="rounded-full px-2 py-0.5 text-[11px] font-medium"
                        style={{ backgroundColor: 'var(--bg-subtle)', color: 'var(--text-secondary)' }}
                      >
                        {t('youBadge')}
                      </span>
                    )}
                    <span
                      className="inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-medium"
                      style={
                        member.role === 'admin'
                          ? {
                              backgroundColor: 'var(--accent-soft)',
                              borderColor: 'var(--accent-soft-border)',
                              color: 'var(--accent-text)',
                            }
                          : {
                              backgroundColor: 'var(--bg-subtle)',
                              borderColor: 'var(--border-subtle)',
                              color: 'var(--text-secondary)',
                            }
                      }
                    >
                      {member.role === 'admin' && <Shield className="w-3 h-3" />}
                      {t(`role_${member.role}`)}
                    </span>
                  </div>
                  <div className="flex flex-wrap items-center gap-2 text-xs mt-0.5" style={{ color: 'var(--text-muted)' }}>
                    <span className="truncate">{member.email}</span>
                    <span>·</span>
                    <span>{t('joinedAt', { date: formatDateTime(member.created_at, locale) })}</span>
                  </div>
                </div>
              </div>

              {isAdmin && !isSelf && (
                <ConfirmInline
                  prompt={t('memberDeleteConfirm', { name: member.name })}
                  onConfirm={() => handleRemoveMember(member.id, member.name)}
                />
              )}
            </div>
          );
        })}
      </div>

      {/* Add Member Modal */}
      {showAdd && isAdmin && (
        <div
          className="fixed inset-0 z-50 flex items-end sm:items-center justify-center p-0 sm:p-4 bg-black/40"
          onClick={(e) => {
            if (e.target === e.currentTarget) setShowAdd(false);
          }}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-labelledby="add-member-title"
            className="w-full sm:max-w-md rounded-t-2xl sm:rounded-2xl border overflow-hidden"
            style={{
              backgroundColor: 'var(--bg-surface)',
              borderColor: 'var(--border-subtle)',
              boxShadow: 'var(--shadow-popover)',
            }}
          >
            <div
              className="flex items-center justify-between px-5 py-4 border-b"
              style={{ borderColor: 'var(--border-subtle)' }}
            >
              <h2 id="add-member-title" className="text-base font-semibold">
                {t('addMemberButton')}
              </h2>
              <button
                type="button"
                onClick={() => setShowAdd(false)}
                className="p-1.5 rounded-lg"
                style={{ color: 'var(--text-muted)' }}
                aria-label={t('close')}
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            <form onSubmit={handleAddMember} className="p-5 space-y-4">
              {error && (
                <div
                  role="alert"
                  className="rounded-xl border px-3 py-2 text-sm"
                  style={{
                    backgroundColor: 'var(--status-danger-bg)',
                    borderColor: 'var(--status-danger-border)',
                    color: 'var(--status-danger-text)',
                  }}
                >
                  {error}
                </div>
              )}

              <div>
                <label
                  htmlFor="member-name"
                  className="block text-xs font-medium mb-1.5"
                  style={{ color: 'var(--text-secondary)' }}
                >
                  {t('memberNameLabel')}
                </label>
                <input
                  id="member-name"
                  type="text"
                  required
                  autoFocus
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder={t('memberNamePlaceholder')}
                  className="w-full rounded-xl border px-3 py-2 text-sm"
                  style={{
                    backgroundColor: 'var(--bg-subtle)',
                    borderColor: 'var(--border-subtle)',
                    color: 'var(--text-primary)',
                  }}
                />
              </div>

              <div>
                <label
                  htmlFor="member-email"
                  className="block text-xs font-medium mb-1.5"
                  style={{ color: 'var(--text-secondary)' }}
                >
                  {t('memberEmailLabel')}
                </label>
                <input
                  id="member-email"
                  type="email"
                  required
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  placeholder={t('memberEmailPlaceholder')}
                  className="w-full rounded-xl border px-3 py-2 text-sm"
                  style={{
                    backgroundColor: 'var(--bg-subtle)',
                    borderColor: 'var(--border-subtle)',
                    color: 'var(--text-primary)',
                  }}
                />
              </div>

              <div>
                <label
                  htmlFor="member-password"
                  className="block text-xs font-medium mb-1.5"
                  style={{ color: 'var(--text-secondary)' }}
                >
                  {t('memberPasswordLabel')}
                </label>
                <input
                  id="member-password"
                  type="password"
                  required
                  minLength={8}
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  placeholder={t('memberPasswordPlaceholder')}
                  className="w-full rounded-xl border px-3 py-2 text-sm"
                  style={{
                    backgroundColor: 'var(--bg-subtle)',
                    borderColor: 'var(--border-subtle)',
                    color: 'var(--text-primary)',
                  }}
                />
              </div>

              <div>
                <span className="block text-xs font-medium mb-1.5" style={{ color: 'var(--text-secondary)' }}>
                  {t('memberRoleLabel')}
                </span>
                <div
                  className="grid grid-cols-2 rounded-xl border p-1 gap-1"
                  style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
                >
                  {(['member', 'admin'] as const).map((r) => (
                    <button
                      key={r}
                      type="button"
                      onClick={() => setRole(r)}
                      className="rounded-lg py-1.5 text-xs font-medium transition-colors"
                      style={
                        role === r
                          ? {
                              backgroundColor: 'var(--bg-surface)',
                              color: 'var(--text-primary)',
                              border: '1px solid var(--border-subtle)',
                            }
                          : { color: 'var(--text-muted)', border: '1px solid transparent' }
                      }
                    >
                      {t(`role_${r}`)}
                    </button>
                  ))}
                </div>
              </div>

              <div
                className="flex items-center justify-end gap-2 pt-3 border-t pb-safe"
                style={{ borderColor: 'var(--border-subtle)' }}
              >
                <button
                  type="button"
                  onClick={() => setShowAdd(false)}
                  className="rounded-xl border px-3.5 py-2 text-sm font-medium"
                  style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-secondary)' }}
                >
                  {t('cancel')}
                </button>
                <button
                  type="submit"
                  disabled={creating || !name.trim() || !email.trim() || password.length < 8}
                  className="rounded-xl px-4 py-2 text-sm font-medium disabled:opacity-50"
                  style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
                >
                  {creating ? t('creating') : t('addMemberButton')}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </div>
  );
}
