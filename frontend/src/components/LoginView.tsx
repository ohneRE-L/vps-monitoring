import React, { useState } from 'react';
import { Activity, AlertCircle, LogIn } from 'lucide-react';
import { apiFetch, setStoredToken } from '../api';
import { AuthUser, PublicConfig, roleLabels } from '../types';
import { Theme } from '../theme';
import { ThemeToggle } from './ThemeToggle';

interface LoginViewProps {
  accounts?: PublicConfig['demo_accounts'];
  onLogin: (user: AuthUser) => void;
  theme: Theme;
  onThemeChange: (theme: Theme) => void;
}

export const LoginView: React.FC<LoginViewProps> = ({ onLogin, theme, onThemeChange, accounts }) => {
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    setLoading(true);
    try {
      const res = await apiFetch<{ token: string; user: AuthUser }>('/api/auth/login', {
        method: 'POST',
        body: JSON.stringify({ username, password }),
      });
      setStoredToken(res.token);
      onLogin(res.user);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Ошибка авторизации');
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="relative flex min-h-dvh items-center justify-center bg-[var(--bg-canvas)] px-4 pt-20 pb-12">
      <div className="absolute top-4 right-4 sm:top-6 sm:right-6">
        <ThemeToggle theme={theme} onChange={onThemeChange} />
      </div>

      <div className="card-modal w-full max-w-md rounded-xl border border-[var(--border-strong)] bg-[var(--bg-surface)] p-5 sm:p-8">
        <div className="mb-6 flex items-center gap-3">
          <div className="flex h-11 w-11 items-center justify-center rounded-lg border border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]">
            <Activity className="h-5 w-5" />
          </div>
          <div>
            <h1 className="text-[22px] font-semibold tracking-tight text-[var(--text-primary)]">InfraPulse</h1>
            <p className="text-[13px] text-[var(--text-secondary)]">Мониторинг и управление серверами</p>
          </div>
        </div>

        {error && (
          <div className="mb-4 flex items-center gap-2 rounded-lg border border-[var(--status-err-border)] bg-[var(--status-err-soft)] px-3.5 py-2.5 text-sm text-[var(--status-err)]">
            <AlertCircle className="h-4 w-4 shrink-0" />
            <span>{error}</span>
          </div>
        )}

        <form onSubmit={submit} className="space-y-4">
          <div>
            <label htmlFor="login-username" className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">
              Логин пользователя
            </label>
            <input
              id="login-username" autoComplete="username"
              type="text"
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              className="w-full rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3.5 py-2.5 text-sm text-[var(--text-primary)] focus:border-[var(--accent)]"
              required
            />
          </div>
          <div>
            <label htmlFor="login-password" className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">
              Пароль
            </label>
            <input
              id="login-password" autoComplete="current-password"
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className="w-full rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3.5 py-2.5 text-sm text-[var(--text-primary)] focus:border-[var(--accent)]"
              required
            />
          </div>
          <button
            type="submit"
            disabled={loading}
            className="flex min-h-11 w-full cursor-pointer items-center justify-center gap-2 rounded-lg bg-[var(--accent)] px-4 py-2.5 text-sm font-semibold text-[var(--accent-fg)] transition-colors duration-150 hover:bg-[var(--accent-hover)] disabled:opacity-50"
          >
            <LogIn className="h-4 w-4" />
            {loading ? 'Вход…' : 'Войти в панель'}
          </button>
        </form>

        {!!accounts?.length && (
          <div className="mt-6 border-t border-[var(--border-subtle)] pt-4">
            <div className="mb-2 text-[13px] text-[var(--text-secondary)]">Локальный деморежим</div>
            <div className="flex flex-wrap gap-2">
              {accounts.map(account => (
                <button key={account.role} type="button" className="soft-btn" onClick={() => {
                  setUsername(account.username);
                  setPassword(account.password);
                  setError('');
                }}>{roleLabels[account.role]}</button>
              ))}
            </div>
          </div>
        )}
      </div>
    </div>
  );
};
