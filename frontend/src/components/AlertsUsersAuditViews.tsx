import React, { useEffect, useState } from 'react';
import { Bell, BellOff, Check, Download, Save, UserPlus, Shield, ScrollText } from 'lucide-react';
import { AlertPage, AuditPage, AuthUser, roleLabels, UserItem, UserRole } from '../types';
import { apiFetch, getStoredToken } from '../api';
import { browserNotifyEnabled, browserNotifyKey } from '../useMonitoring';
import { Incident } from './Incident';

export const AlertsView: React.FC<{ user: AuthUser; summary?: AlertPage; onRefresh: () => void }> = ({
  user,
  summary,
  onRefresh,
}) => {
  const [activeOnly, setActiveOnly] = useState(true);
  const [incident, setIncident] = useState<number>();
  const [page, setPage] = useState(1);
  const [result, setResult] = useState<AlertPage>();
  const [failed, setFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  const [error, setError] = useState('');
  useEffect(() => {
    const controller = new AbortController();
    const path = '/api/alerts?page=' + page + (activeOnly ? '&active=1' : '');
    apiFetch<AlertPage>(path, { signal: controller.signal }).then(data => {
      if (controller.signal.aborted) return;
      if (!data.items.length && page > 1) { setPage(1); return; }
      setResult(data);
      setFailed(false);
    }).catch(() => { if (!controller.signal.aborted) setFailed(true); });
    return () => controller.abort();
  }, [page, activeOnly, summary, retry]);
  const alerts = result?.items ?? [];
  const [tgToken, setTgToken] = useState('');
  const [configured, setConfigured] = useState(false);
  const [clearToken, setClearToken] = useState(false);
  const [tgChat, setTgChat] = useState('');
  const [smtpHost, setSmtpHost] = useState('');
  const [email, setEmail] = useState('');
  const [saved, setSaved] = useState(false);
  const [notifyOn, setNotifyOn] = useState(() => browserNotifyEnabled(user.id));

  const toggleBrowserNotify = async () => {
    setError('');
    if (typeof Notification === 'undefined') {
      setError('Этот браузер не поддерживает системные уведомления.');
      return;
    }
    if (notifyOn) {
      try { localStorage.setItem(browserNotifyKey(user.id), '0'); } catch { /* Ignored */ }
      setNotifyOn(false);
      return;
    }
    const permission = Notification.permission === 'granted' ? 'granted' : await Notification.requestPermission();
    if (permission !== 'granted') {
      setError('Доступ к уведомлениям браузера запрещён в настройках сайта.');
      return;
    }
    try { localStorage.setItem(browserNotifyKey(user.id), '1'); } catch { /* Ignored */ }
    setNotifyOn(true);
  };

  useEffect(() => {
    if (user.role === 'Administrator') {
      apiFetch<{
        telegram_configured: boolean;
        telegram_chat_id: string;
        smtp_host: string;
        alert_email: string;
      }>('/api/settings/gateway').then((g) => {
        setConfigured(g.telegram_configured);
        setTgChat(g.telegram_chat_id);
        setSmtpHost(g.smtp_host);
        setEmail(g.alert_email);
      }).catch(() => setError('Не удалось загрузить настройки уведомлений'));
    }
  }, [user.role]);

  const acknowledge = async (id?: number) => {
    setError('');
    try {
      await apiFetch(id ? '/api/alerts/' + id + '/ack' : '/api/alerts/ack-all', { method: 'POST' });
      setRetry(n => n + 1);
      onRefresh();
    } catch { setError('Не удалось подтвердить инциденты'); }
  };

  const saveGateway = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    try {
      await apiFetch('/api/settings/gateway', {
      method: 'PUT',
      body: JSON.stringify({
        telegram_bot_token: tgToken,
        clear_token: clearToken,
        telegram_chat_id: tgChat,
        smtp_host: smtpHost,
        alert_email: email,
      }),
    });
    } catch { setError('Не удалось сохранить настройки'); return; }
    setConfigured(!clearToken && (configured || Boolean(tgToken.trim())));
    setTgToken('');
    setClearToken(false);
    setSaved(true);
    setTimeout(() => setSaved(false), 2000);
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-[22px] font-semibold tracking-tight text-[var(--text-primary)]">
            Уведомления
          </h1>
          <p className="text-sm text-[var(--text-secondary)]">
            События мониторинга и проверки доступности
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            onClick={() => void toggleBrowserNotify()}
            aria-pressed={notifyOn}
            title="Показывать уведомления о новых инцидентах, пока открыта вкладка"
            className="flex min-h-9 cursor-pointer items-center gap-1.5 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] px-3.5 py-2 text-[13px] font-medium text-[var(--text-primary)] hover:border-[var(--accent-border)]"
          >
            {notifyOn ? <Bell className="h-4 w-4 text-[var(--accent-text)]" /> : <BellOff className="h-4 w-4 text-[var(--text-muted)]" />}
            {notifyOn ? 'Уведомления вкл.' : 'Уведомления браузера'}
          </button>
          {!!summary?.total && user.role !== 'Viewer' && (
            <button
              onClick={() => acknowledge()}
              className="flex min-h-9 cursor-pointer items-center gap-1.5 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] px-3.5 py-2 text-[13px] font-medium text-[var(--text-primary)] hover:border-[var(--accent-border)] hover:text-[var(--accent-text)]"
            >
              <Check className="h-4 w-4 text-[var(--status-ok)]" />
              Квитировать все
            </button>
          )}
        </div>
      </div>

      {error && <div role="alert" className="data-error">{error}</div>}
      {user.role === 'Administrator' && (
        <details>
          <summary className="mb-2 cursor-pointer text-sm font-medium">Настройки доставки</summary>
        <form
          onSubmit={saveGateway}
          className="grid gap-4 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-5 md:grid-cols-2"
        >
          <div>
            <label className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">
              Telegram Bot Token
            </label>
            <input
              type="password"
              value={tgToken}
              onChange={(e) => setTgToken(e.target.value)}
              disabled={clearToken}
              placeholder={configured ? 'Токен сохранён · введите новый для замены' : 'Введите токен бота'}
              className="w-full rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3 py-2 font-mono text-[13px] text-[var(--text-primary)]"
            />
            {configured && <label className="mt-2 flex gap-2 text-sm"><input type="checkbox" checked={clearToken}
              onChange={event => setClearToken(event.target.checked)} />Удалить сохранённый токен</label>}
          </div>
          <div>
            <label className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">
              Telegram Chat ID
            </label>
            <input
              type="text"
              value={tgChat}
              onChange={(e) => setTgChat(e.target.value)}
              placeholder="-100123456789"
              className="w-full rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3 py-2 font-mono text-[13px] text-[var(--text-primary)]"
            />
          </div>
          <div>
            <label className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">SMTP Host</label>
            <input
              type="text"
              value={smtpHost}
              onChange={(e) => setSmtpHost(e.target.value)}
              placeholder="smtp.example.com:587"
              className="w-full rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3 py-2 font-mono text-[13px] text-[var(--text-primary)]"
            />
          </div>
          <div>
            <label className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">
              Email получателя
            </label>
            <input
              type="email"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              placeholder="noc@company.local"
              className="w-full rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3 py-2 font-mono text-[13px] text-[var(--text-primary)]"
            />
          </div>
          <div className="flex justify-end md:col-span-2">
            <button
              type="submit"
              className="flex min-h-9 cursor-pointer items-center gap-2 rounded-lg bg-[var(--accent)] px-4 py-2 text-[13px] font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)]"
            >
              <Save className="h-4 w-4" />
              {saved ? 'Сохранено' : 'Сохранить настройки шлюза'}
            </button>
          </div>
        </form>
        </details>
      )}

      <div className="view-switch w-fit">
        {[true, false].map(active => <button key={String(active)} aria-pressed={activeOnly === active} onClick={() => {
          if (active !== activeOnly) { setPage(1); setResult(undefined); setActiveOnly(active); }
        }}>{active ? 'Активные' + (summary ? ' (' + summary.total + ')' : '') : 'Вся история'}</button>)}
      </div>
      {failed && <div role="alert" className="data-error">Не удалось загрузить события.
        <button onClick={() => setRetry(n => n+1)}>Повторить</button>
      </div>}
      <div className="divide-y divide-[var(--border-subtle)] overflow-hidden rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)]">
        {alerts.map((a) => (
          <div key={a.id} className="flex flex-wrap items-center justify-between gap-3 px-4 py-3.5">
            <div className="flex min-w-0 items-start gap-3 [overflow-wrap:anywhere]">
              <Bell
                className="mt-0.5 h-4 w-4 shrink-0"
                style={{
                  color:
                    a.severity === 'critical'
                      ? 'var(--status-err)'
                      : a.severity === 'info'
                      ? 'var(--status-info)'
                      : 'var(--status-warn)',
                }}
              />
              <div>
                <button className="cursor-pointer text-left text-sm font-medium text-[var(--text-primary)] hover:text-[var(--accent-text)] hover:underline"
                  onClick={() => setIncident(a.id)}>{a.message}</button>
                <div className="text-[13px] tabular-nums text-[var(--text-muted)]">
                  {new Date(a.created_at).toLocaleString('ru-RU')} · правило:{' '}
                  <span className="font-mono">{a.rule_name.startsWith('low_disk_') ? 'Раздел диска' : a.rule_name}</span>
                  {(a.event_count ?? 0) > 1 && ' · Уведомлений ' + a.event_count}
                </div>
              </div>
            </div>
            <div className="flex items-center gap-3">
              <span
                className="text-[13px] font-medium"
                style={{
                  color:
                    a.status === 'active'
                      ? 'var(--status-err)'
                      : a.status === 'resolved'
                      ? 'var(--status-ok)'
                      : 'var(--text-muted)',
                }}
              >
                {a.status === 'active' ? 'Активен' : a.status === 'resolved' ? 'Решён' : 'Квитирован'}
              </span>
              {a.status === 'active' && user.role !== 'Viewer' && (
                <button
                  onClick={() => acknowledge(a.id)}
                  className="flex cursor-pointer items-center gap-1 rounded-lg border border-[var(--border-strong)] px-3 py-1 text-[13px] text-[var(--text-primary)] hover:bg-[var(--bg-muted)]"
                >
                  <Check className="h-3.5 w-3.5 text-[var(--status-ok)]" />
                  Квитировать
                </button>
              )}
            </div>
          </div>
        ))}
        {!result && !failed && <div className="p-6">Загрузка…</div>}
        {result && alerts.length === 0 && (
          <div className="p-8 text-center text-sm text-[var(--text-muted)]">Инцидентов не зафиксировано</div>
        )}
      </div>
      {incident && <Incident id={incident} user={user} close={() => setIncident(undefined)} refresh={onRefresh} />}
      {result && result.total > result.page_size && (
        <div className="flex flex-wrap items-center justify-center gap-3">
          <button className="soft-btn" disabled={page === 1} onClick={() => setPage(n => n-1)}>Назад</button>
          <span>{result.page} из {Math.ceil(result.total / result.page_size)}</span>
          <button className="soft-btn" disabled={page * result.page_size >= result.total} onClick={() => setPage(n => n+1)}>Далее</button>
        </div>
      )}
    </div>
  );
};

export const UsersRBACView: React.FC = () => {
  const [users, setUsers] = useState<UserItem[]>([]);
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [role, setRole] = useState<UserRole>('Operator');
  const [error, setError] = useState('');

  const load = () => apiFetch<UserItem[]>('/api/users').then(data => { setUsers(data); setError(''); })
    .catch(() => setError('Не удалось загрузить пользователей'));
  useEffect(() => {
    void load();
  }, []);

  const createUser = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    try {
      await apiFetch('/api/users', {
        method: 'POST',
        body: JSON.stringify({ username, password, role }),
      });
      setUsername('');
      setPassword('');
      await load();
    } catch (err) { setError(err instanceof Error ? err.message : 'Не удалось создать пользователя'); }
  };

  const updateUser = async (id: number, patch: { role?: UserRole; is_active?: boolean }) => {
    setError('');
    try {
      await apiFetch(`/api/users/${id}`, {
        method: 'PUT',
        body: JSON.stringify(patch),
      });
      await load();
    } catch (err) { setError(err instanceof Error ? err.message : 'Не удалось обновить пользователя'); }
  };

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-[22px] font-semibold tracking-tight text-[var(--text-primary)]">
          Пользователи и роли
        </h1>
        <p className="text-sm text-[var(--text-secondary)]">Права доступа по ролям</p>
      </div>
      {error && <div role="alert" className="data-error">{error}</div>}

      {/* RBAC Matrix */}
      <div className="overflow-x-auto rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)]">
        <table className="w-full text-left text-sm">
          <thead>
            <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-muted)]/60 text-[13px] font-medium text-[var(--text-secondary)]">
              <th className="px-4 py-2.5">Функциональный модуль / Операция</th>
              <th className="px-4 py-2.5">{roleLabels.Administrator}</th>
              <th className="px-4 py-2.5">{roleLabels.Operator}</th>
              <th className="px-4 py-2.5">{roleLabels.Viewer}</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--border-subtle)] text-[13px] text-[var(--text-primary)]">
            <tr>
              <td className="px-4 py-2.5">Обзор узлов и графики</td>
              <td className="px-4 py-2.5 font-medium text-[var(--status-ok)]">Полный доступ</td>
              <td className="px-4 py-2.5 font-medium text-[var(--status-ok)]">Полный доступ</td>
              <td className="px-4 py-2.5 text-[var(--text-secondary)]">Только просмотр</td>
            </tr>
            <tr>
              <td className="px-4 py-2.5">Добавление и удаление серверов и агентов</td>
              <td className="px-4 py-2.5 font-medium text-[var(--status-ok)]">Разрешено</td>
              <td className="px-4 py-2.5 text-[var(--status-err)]">Запрещено</td>
              <td className="px-4 py-2.5 text-[var(--status-err)]">Запрещено</td>
            </tr>
            <tr>
              <td className="px-4 py-2.5">Передача файлов и директорий (P2P)</td>
              <td className="px-4 py-2.5 font-medium text-[var(--status-ok)]">Любые пути и папки</td>
              <td className="px-4 py-2.5 text-[var(--status-warn)]">С подтверждения админа</td>
              <td className="px-4 py-2.5 text-[var(--status-err)]">Запрещено</td>
            </tr>
            <tr>
              <td className="px-4 py-2.5">Файловый менеджер</td>
              <td className="px-4 py-2.5 font-medium text-[var(--status-ok)]">Разрешено</td>
              <td className="px-4 py-2.5 font-medium text-[var(--status-ok)]">Разрешено</td>
              <td className="px-4 py-2.5 text-[var(--status-err)]">Запрещено</td>
            </tr>
            <tr>
              <td className="px-4 py-2.5">Удалённое выполнение команд</td>
              <td className="px-4 py-2.5 font-medium text-[var(--status-ok)]">Разрешено</td>
              <td className="px-4 py-2.5 text-[var(--status-warn)]">Ограничено (диагностика)</td>
              <td className="px-4 py-2.5 text-[var(--status-err)]">Запрещено</td>
            </tr>
            <tr>
              <td className="px-4 py-2.5">Управление пользователями и журнал аудита</td>
              <td className="px-4 py-2.5 font-medium text-[var(--status-ok)]">Полный доступ</td>
              <td className="px-4 py-2.5 text-[var(--status-err)]">Запрещено</td>
              <td className="px-4 py-2.5 text-[var(--status-err)]">Запрещено</td>
            </tr>
          </tbody>
        </table>
      </div>

      {/* Add User */}
      <form
        onSubmit={createUser}
        className="flex flex-wrap items-end gap-3 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-4"
      >
        <div>
          <label className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">Логин</label>
          <input
            type="text"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            className="rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3 py-1.5 text-sm text-[var(--text-primary)]"
            required
          />
        </div>
        <div>
          <label className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">Пароль</label>
          <input
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            className="rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3 py-1.5 text-sm text-[var(--text-primary)]"
            required
          />
        </div>
        <div>
          <label className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">Роль</label>
          <select
            value={role}
            onChange={(e) => setRole(e.target.value as UserRole)}
            className="rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3 py-1.5 text-sm text-[var(--text-primary)]"
          >
            <option value="Administrator">{roleLabels.Administrator}</option>
            <option value="Operator">{roleLabels.Operator}</option>
            <option value="Viewer">{roleLabels.Viewer}</option>
          </select>
        </div>
        <button
          type="submit"
          className="flex min-h-9 cursor-pointer items-center gap-1.5 rounded-lg bg-[var(--accent)] px-4 py-2 text-[13px] font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)]"
        >
          <UserPlus className="h-4 w-4" />
          Создать пользователя
        </button>
      </form>

      <div className="overflow-x-auto rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)]">
        <table className="w-full text-left text-sm">
          <thead>
            <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-muted)]/60 text-[13px] font-medium text-[var(--text-secondary)]">
              <th className="px-4 py-2.5">Пользователь</th>
              <th className="px-4 py-2.5">Роль</th>
              <th className="px-4 py-2.5">Статус</th>
              <th className="px-4 py-2.5">Последний вход</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--border-subtle)]">
            {users.map((u) => (
              <tr key={u.id}>
                <td className="px-4 py-2.5 font-medium text-[var(--text-primary)]">{u.username}</td>
                <td className="px-4 py-2.5">
                  <div className="inline-flex items-center gap-1.5">
                    <Shield className="h-3.5 w-3.5 text-[var(--accent-text)]" />
                    <select
                      value={u.role}
                      onChange={(e) => updateUser(u.id, { role: e.target.value as UserRole })}
                      className="rounded-md border border-[var(--border-strong)] bg-[var(--bg-inset)] px-2.5 py-1 text-[13px] text-[var(--text-primary)]"
                    >
                      <option value="Administrator">{roleLabels.Administrator}</option>
                      <option value="Operator">{roleLabels.Operator}</option>
                      <option value="Viewer">{roleLabels.Viewer}</option>
                    </select>
                  </div>
                </td>
                <td className="px-4 py-2.5">
                  <button
                    type="button"
                    onClick={() => updateUser(u.id, { is_active: !u.is_active })}
                    className="cursor-pointer text-[13px] font-medium hover:underline"
                    style={{ color: u.is_active ? 'var(--status-ok)' : 'var(--status-err)' }}
                  >
                    {u.is_active ? 'Активен' : 'Отключён'}
                  </button>
                </td>
                <td className="px-4 py-2.5 text-[13px] tabular-nums text-[var(--text-secondary)]">
                  {u.last_login_at ? new Date(u.last_login_at).toLocaleString('ru-RU') : '—'}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
};

export const AuditLogsView: React.FC<{ user: AuthUser }> = ({ user }) => {
  const [data, setData] = useState<AuditPage>();
  const [query, setQuery] = useState('');
  const [resultFilter, setResultFilter] = useState('');
  const [fromDate, setFromDate] = useState('');
  const [toDate, setToDate] = useState('');
  const [page, setPage] = useState(1);
  const [error, setError] = useState('');
  const [incident, setIncident] = useState<number>();
  const [exporting, setExporting] = useState(false);

  const buildParams = (includePage: boolean) => {
    const p = new URLSearchParams();
    if (query.trim()) p.set('q', query.trim());
    if (resultFilter) p.set('result', resultFilter);
    if (fromDate) p.set('from', new Date(fromDate + 'T00:00:00').toISOString());
    if (toDate) {
      const end = new Date(toDate + 'T00:00:00');
      end.setDate(end.getDate() + 1);
      p.set('to', end.toISOString());
    }
    if (includePage) p.set('page', String(page));
    return p;
  };

  useEffect(() => {
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      const qs = buildParams(true).toString();
      apiFetch<AuditPage>('/api/audit-logs?' + qs, { signal: controller.signal })
        .then(res => { if (!controller.signal.aborted) { setData(res); setError(''); } })
        .catch(() => { if (!controller.signal.aborted) setError('Не удалось загрузить журнал аудита'); });
    }, 150);
    return () => { controller.abort(); clearTimeout(timer); };
  }, [query, resultFilter, fromDate, toDate, page]);

  const exportCSV = async () => {
    setError('');
    setExporting(true);
    try {
      const params = buildParams(false);
      params.set('format', 'csv');
      const token = getStoredToken();
      const res = await fetch('/api/audit-logs?' + params.toString(), {
        headers: token ? { Authorization: `Bearer ${token}` } : undefined,
      });
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      const blob = await res.blob();
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = 'infrapulse-audit.csv';
      document.body.appendChild(a);
      a.click();
      a.remove();
      URL.revokeObjectURL(url);
    } catch {
      setError('Не удалось выгрузить CSV');
    } finally {
      setExporting(false);
    }
  };

  const logs = data?.items ?? [];
  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-[22px] font-semibold tracking-tight text-[var(--text-primary)]">
            Централизованный журнал аудита
          </h1>
          <p className="text-sm text-[var(--text-secondary)]">
            Хронологический реестр действий пользователей и событий безопасности
          </p>
        </div>
        <button type="button" onClick={() => void exportCSV()} disabled={exporting} className="soft-btn text-[13px]">
          <Download />
          {exporting ? 'Выгрузка…' : 'Экспорт CSV'}
        </button>
      </div>

      <div className="flex flex-wrap items-end gap-3 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-4">
        <label className="min-w-44 grow text-[13px] text-[var(--text-secondary)]">
          Поиск
          <input
            type="search"
            value={query}
            onChange={e => { setPage(1); setQuery(e.target.value); }}
            placeholder="пользователь, операция, узел, детали…"
            className="mt-1 w-full rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3 py-1.5 text-sm text-[var(--text-primary)]"
          />
        </label>
        <label className="text-[13px] text-[var(--text-secondary)]">
          Результат
          <select
            value={resultFilter}
            onChange={e => { setPage(1); setResultFilter(e.target.value); }}
            className="mt-1 block rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-2.5 py-1.5 text-sm text-[var(--text-primary)]"
          >
            <option value="">Все</option>
            <option value="success">Успешно</option>
            <option value="denied">Отказано</option>
            <option value="error">Ошибка</option>
            <option value="started">Начато</option>
            <option value="unknown">Результат неизвестен</option>
          </select>
        </label>
        <label className="text-[13px] text-[var(--text-secondary)]">
          С даты
          <input
            type="date"
            value={fromDate}
            onChange={e => { setPage(1); setFromDate(e.target.value); }}
            className="mt-1 block rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-2.5 py-1.5 text-sm text-[var(--text-primary)]"
          />
        </label>
        <label className="text-[13px] text-[var(--text-secondary)]">
          По дату
          <input
            type="date"
            value={toDate}
            onChange={e => { setPage(1); setToDate(e.target.value); }}
            className="mt-1 block rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-2.5 py-1.5 text-sm text-[var(--text-primary)]"
          />
        </label>
      </div>

      {error && <div role="alert" className="data-error">{error}</div>}

      <div className="overflow-x-auto rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)]">
        <table className="w-full text-left text-sm">
          <thead>
            <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-muted)]/60 text-[13px] font-medium text-[var(--text-secondary)]">
              <th className="px-4 py-2.5">Время</th>
              <th className="px-4 py-2.5">Пользователь</th>
              <th className="px-4 py-2.5">Операция</th>
              <th className="px-4 py-2.5">Узел / Объект</th>
              <th className="px-4 py-2.5">Инцидент</th>
              <th className="px-4 py-2.5">Детали</th>
              <th className="px-4 py-2.5">Результат</th>
              <th className="px-4 py-2.5">IP-адрес</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--border-subtle)] text-[13px]">
            {logs.map((l) => (
              <tr key={l.id}>
                <td className="px-4 py-2.5 whitespace-nowrap tabular-nums text-[var(--text-secondary)]">
                  {new Date(l.created_at).toLocaleString('ru-RU')}
                </td>
                <td className="px-4 py-2.5 font-medium text-[var(--text-primary)]">{l.username}</td>
                <td className="px-4 py-2.5 font-mono text-[var(--accent-text)]">{l.action}</td>
                <td className="px-4 py-2.5 text-[var(--text-primary)]">{l.target_name || '—'}</td>
                <td className="px-4 py-2.5 tabular-nums">
                  {l.alert_id ? (
                    <button type="button" className="cursor-pointer font-medium text-[var(--accent-text)] hover:underline"
                      onClick={() => setIncident(l.alert_id!)}>
                      №{l.alert_id}
                    </button>
                  ) : '—'}
                </td>
                <td className="max-w-xs truncate px-4 py-2.5 font-mono text-[var(--text-secondary)]" title={l.details}>
                  {l.details}
                </td>
                <td className="px-4 py-2.5">
                  <span
                    className="font-medium"
                    style={{ color: l.result === 'success' ? 'var(--status-ok)' : l.result === 'started' ? 'var(--status-info)' : 'var(--status-err)' }}
                  >
                    {{success: 'Успешно', denied: 'Отказано', error: 'Ошибка', started: 'Начато', unknown: 'Результат неизвестен'}[l.result]}
                  </span>
                </td>
                <td className="px-4 py-2.5 font-mono text-[var(--text-muted)]">{l.ip_address}</td>
              </tr>
            ))}
            {!data && !error && (
              <tr><td colSpan={8} className="px-4 py-6 text-center text-sm text-[var(--text-muted)]">Загрузка…</td></tr>
            )}
            {data && logs.length === 0 && (
              <tr>
                <td colSpan={8} className="px-4 py-8 text-center text-sm text-[var(--text-muted)]">
                  <ScrollText className="mx-auto mb-2 h-6 w-6 opacity-40" />
                  Записи аудита отсутствуют
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
      {data && data.total > data.page_size && (
        <div className="flex flex-wrap items-center justify-center gap-3 text-sm tabular-nums">
          <button type="button" className="soft-btn" disabled={page === 1} onClick={() => setPage(n => n - 1)}>Назад</button>
          <span>{data.page} из {Math.ceil(data.total / data.page_size)} ({data.total})</span>
          <button type="button" className="soft-btn" disabled={page * data.page_size >= data.total} onClick={() => setPage(n => n + 1)}>Далее</button>
        </div>
      )}
      {incident && <Incident id={incident} user={user} close={() => setIncident(undefined)} refresh={() => {}} />}
    </div>
  );
};
