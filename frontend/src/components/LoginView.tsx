import React, { useState } from 'react';
import { Server, ShieldCheck, AlertCircle, LogIn } from 'lucide-react';
import { apiFetch, setStoredToken } from '../api';
import { AuthUser } from '../types';

interface LoginViewProps {
  onLogin: (user: AuthUser) => void;
}

export const LoginView: React.FC<LoginViewProps> = ({ onLogin }) => {
  const [username, setUsername] = useState('admin');
  const [password, setPassword] = useState('admin123');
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

  const fillDemo = (u: string, p: string) => {
    setUsername(u);
    setPassword(p);
    setError('');
  };

  return (
    <div className="flex min-h-dvh items-center justify-center bg-[#0F172A] px-4 py-12">
      <div className="w-full max-w-md rounded-2xl border border-slate-700/80 bg-[#1B2336]/95 p-8 shadow-2xl backdrop-blur-md">
        <div className="mb-6 flex items-center gap-3">
          <div className="flex h-11 w-11 items-center justify-center rounded-xl border border-emerald-500/30 bg-emerald-500/15 text-emerald-400">
            <Server className="h-6 w-6" />
          </div>
          <div>
            <h1 className="text-xl font-semibold tracking-tight text-slate-100">InfraPulse</h1>
            <p className="text-xs text-slate-400">Мониторинг и управление серверами</p>
          </div>
        </div>

        {error && (
          <div className="mb-4 flex items-center gap-2 rounded-lg border border-red-500/40 bg-red-500/10 px-3 py-2.5 text-sm text-red-300">
            <AlertCircle className="h-4 w-4 shrink-0" />
            <span>{error}</span>
          </div>
        )}

        <form onSubmit={submit} className="space-y-4">
          <div>
            <label className="mb-1.5 block text-xs font-medium text-slate-300">Логин пользователя</label>
            <input
              type="text"
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              className="w-full rounded-lg border border-slate-600 bg-[#0F172A] px-3.5 py-2.5 text-sm text-slate-100 outline-none transition focus:border-emerald-500 focus:ring-1 focus:ring-emerald-500"
              required
            />
          </div>
          <div>
            <label className="mb-1.5 block text-xs font-medium text-slate-300">Пароль</label>
            <input
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className="w-full rounded-lg border border-slate-600 bg-[#0F172A] px-3.5 py-2.5 text-sm text-slate-100 outline-none transition focus:border-emerald-500 focus:ring-1 focus:ring-emerald-500"
              required
            />
          </div>
          <button
            type="submit"
            disabled={loading}
            className="flex w-full cursor-pointer items-center justify-center gap-2 rounded-lg bg-[#22C55E] px-4 py-2.5 text-sm font-semibold text-slate-950 transition hover:bg-emerald-400 disabled:opacity-50"
          >
            <LogIn className="h-4 w-4" />
            {loading ? 'Вход...' : 'Войти в панель'}
          </button>
        </form>

        <div className="mt-6 border-t border-slate-700/70 pt-4">
          <div className="mb-2 flex items-center gap-1.5 text-xs font-medium text-slate-400">
            <ShieldCheck className="h-3.5 w-3.5 text-emerald-400" />
            <span>Ролевые учётные записи (RBAC):</span>
          </div>
          <div className="grid grid-cols-3 gap-2">
            <button
              type="button"
              onClick={() => fillDemo('admin', 'admin123')}
              className="cursor-pointer rounded-lg border border-slate-700 bg-[#272F42] px-2 py-1.5 text-xs text-slate-200 transition hover:border-emerald-500/50"
            >
              Administrator
            </button>
            <button
              type="button"
              onClick={() => fillDemo('operator', 'operator123')}
              className="cursor-pointer rounded-lg border border-slate-700 bg-[#272F42] px-2 py-1.5 text-xs text-slate-200 transition hover:border-emerald-500/50"
            >
              Operator
            </button>
            <button
              type="button"
              onClick={() => fillDemo('viewer', 'viewer123')}
              className="cursor-pointer rounded-lg border border-slate-700 bg-[#272F42] px-2 py-1.5 text-xs text-slate-200 transition hover:border-emerald-500/50"
            >
              Viewer
            </button>
          </div>
        </div>
      </div>
    </div>
  );
};
