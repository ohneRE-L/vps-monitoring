import React, { useEffect, useState } from 'react';
import { Bell, Check, Save, UserPlus, Shield, ScrollText } from 'lucide-react';
import { AlertItem, AuditLogItem, AuthUser, UserItem, UserRole } from '../types';
import { apiFetch } from '../api';

export const AlertsView: React.FC<{ user: AuthUser; alerts: AlertItem[]; onRefresh: () => void }> = ({
  user,
  alerts,
  onRefresh,
}) => {
  const [tgToken, setTgToken] = useState('');
  const [tgChat, setTgChat] = useState('');
  const [smtpHost, setSmtpHost] = useState('');
  const [email, setEmail] = useState('');
  const [saved, setSaved] = useState(false);

  useEffect(() => {
    if (user.role === 'Administrator') {
      apiFetch<{
        telegram_bot_token: string;
        telegram_chat_id: string;
        smtp_host: string;
        alert_email: string;
      }>('/api/settings/gateway').then((g) => {
        setTgToken(g.telegram_bot_token);
        setTgChat(g.telegram_chat_id);
        setSmtpHost(g.smtp_host);
        setEmail(g.alert_email);
      });
    }
  }, [user.role]);

  const ack = async (id: number) => {
    await apiFetch(`/api/alerts/${id}/ack`, { method: 'POST' });
    onRefresh();
  };

  const ackAll = async () => {
    await apiFetch('/api/alerts/ack-all', { method: 'POST' });
    onRefresh();
  };

  const saveGateway = async (e: React.FormEvent) => {
    e.preventDefault();
    await apiFetch('/api/settings/gateway', {
      method: 'PUT',
      body: JSON.stringify({
        telegram_bot_token: tgToken,
        telegram_chat_id: tgChat,
        smtp_host: smtpHost,
        alert_email: email,
      }),
    });
    setSaved(true);
    setTimeout(() => setSaved(false), 2000);
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h2 className="text-xl font-semibold text-slate-100">Оповещения и шлюз уведомлений</h2>
          <p className="text-sm text-slate-400">Автоматический контроль порогов (CPU/RAM/Диск &gt; 90%, сбои проверок)</p>
        </div>
        {alerts.some((a) => a.status === 'active') && user.role !== 'Viewer' && (
          <button
            onClick={ackAll}
            className="flex cursor-pointer items-center gap-1.5 rounded-lg border border-slate-600 bg-[#1B2336] px-3.5 py-2 text-xs font-medium text-slate-200 hover:border-emerald-500/50 hover:text-emerald-400"
          >
            <Check className="h-3.5 w-3.5 text-emerald-400" />
            Квитировать все
          </button>
        )}
      </div>

      {user.role === 'Administrator' && (
        <form
          onSubmit={saveGateway}
          className="grid gap-4 rounded-xl border border-slate-700/70 bg-[#1B2336] p-5 md:grid-cols-2"
        >
          <div>
            <label className="mb-1 block text-xs text-slate-300">Telegram Bot Token</label>
            <input
              type="password"
              value={tgToken}
              onChange={(e) => setTgToken(e.target.value)}
              placeholder="123456:ABC-DEF..."
              className="w-full rounded-lg border border-slate-600 bg-[#0F172A] px-3 py-2 font-mono text-xs text-slate-100"
            />
          </div>
          <div>
            <label className="mb-1 block text-xs text-slate-300">Telegram Chat ID</label>
            <input
              type="text"
              value={tgChat}
              onChange={(e) => setTgChat(e.target.value)}
              placeholder="-100123456789"
              className="w-full rounded-lg border border-slate-600 bg-[#0F172A] px-3 py-2 font-mono text-xs text-slate-100"
            />
          </div>
          <div>
            <label className="mb-1 block text-xs text-slate-300">SMTP Host</label>
            <input
              type="text"
              value={smtpHost}
              onChange={(e) => setSmtpHost(e.target.value)}
              placeholder="smtp.example.com:587"
              className="w-full rounded-lg border border-slate-600 bg-[#0F172A] px-3 py-2 font-mono text-xs text-slate-100"
            />
          </div>
          <div>
            <label className="mb-1 block text-xs text-slate-300">Email получателя</label>
            <input
              type="email"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              placeholder="noc@company.local"
              className="w-full rounded-lg border border-slate-600 bg-[#0F172A] px-3 py-2 font-mono text-xs text-slate-100"
            />
          </div>
          <div className="flex justify-end md:col-span-2">
            <button
              type="submit"
              className="flex cursor-pointer items-center gap-2 rounded-lg bg-[#22C55E] px-4 py-2 text-xs font-semibold text-slate-950"
            >
              <Save className="h-3.5 w-3.5" />
              {saved ? 'Сохранено' : 'Сохранить настройки шлюза'}
            </button>
          </div>
        </form>
      )}

      <div className="space-y-2">
        {alerts.map((a) => (
          <div
            key={a.id}
            className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-slate-700/70 bg-[#1B2336] px-4 py-3"
          >
            <div className="flex items-center gap-3">
              <Bell
                className={`h-4 w-4 ${
                  a.severity === 'critical' ? 'text-red-400' : 'text-amber-400'
                }`}
              />
              <div>
                <div className="text-sm font-medium text-slate-100">{a.message}</div>
                <div className="font-mono text-xs text-slate-400">
                  {new Date(a.created_at).toLocaleString('ru-RU')} · правило: {a.rule_name}
                </div>
              </div>
            </div>
            <div className="flex items-center gap-2">
              <span
                className={`rounded-full px-2.5 py-0.5 text-xs ${
                  a.status === 'active'
                    ? 'bg-red-500/15 text-red-400'
                    : 'bg-slate-700 text-slate-300'
                }`}
              >
                {a.status === 'active' ? 'Активен' : 'Квитирован'}
              </span>
              {a.status === 'active' && user.role !== 'Viewer' && (
                <button
                  onClick={() => ack(a.id)}
                  className="flex cursor-pointer items-center gap-1 rounded-lg border border-slate-600 px-2.5 py-1 text-xs text-slate-200 hover:bg-slate-800"
                >
                  <Check className="h-3.5 w-3.5 text-emerald-400" />
                  Квитировать
                </button>
              )}
            </div>
          </div>
        ))}
        {alerts.length === 0 && (
          <div className="rounded-xl border border-slate-700/70 bg-[#1B2336] p-8 text-center text-sm text-slate-400">
            Инцидентов не зафиксировано
          </div>
        )}
      </div>
    </div>
  );
};

export const UsersRBACView: React.FC = () => {
  const [users, setUsers] = useState<UserItem[]>([]);
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [role, setRole] = useState<UserRole>('Operator');

  const load = () => apiFetch<UserItem[]>('/api/users').then(setUsers);
  useEffect(() => {
    load();
  }, []);

  const createUser = async (e: React.FormEvent) => {
    e.preventDefault();
    await apiFetch('/api/users', {
      method: 'POST',
      body: JSON.stringify({ username, password, role }),
    });
    setUsername('');
    setPassword('');
    load();
  };

  const updateUser = async (id: number, patch: { role?: UserRole; is_active?: boolean }) => {
    await apiFetch(`/api/users/${id}`, {
      method: 'PUT',
      body: JSON.stringify(patch),
    });
    load();
  };

  return (
    <div className="space-y-6">
      <div>
        <h2 className="text-xl font-semibold text-slate-100">Пользователи и ролевая модель (RBAC)</h2>
        <p className="text-sm text-slate-400">Матрица разграничения прав доступа (Таблица 1.1)</p>
      </div>

      {/* RBAC Matrix */}
      <div className="overflow-x-auto rounded-xl border border-slate-700/70 bg-[#1B2336]">
        <table className="w-full text-left text-xs">
          <thead>
            <tr className="border-b border-slate-700 bg-[#272F42]/60 text-slate-300">
              <th className="px-4 py-2.5">Функциональный модуль / Операция</th>
              <th className="px-4 py-2.5">Administrator</th>
              <th className="px-4 py-2.5">Operator</th>
              <th className="px-4 py-2.5">Viewer</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-800 text-slate-300">
            <tr>
              <td className="px-4 py-2.5">Дашборд мониторинга и графики метрик</td>
              <td className="px-4 py-2.5 text-emerald-400">Полный доступ</td>
              <td className="px-4 py-2.5 text-emerald-400">Полный доступ</td>
              <td className="px-4 py-2.5 text-slate-400">Только просмотр</td>
            </tr>
            <tr>
              <td className="px-4 py-2.5">Добавление и удаление серверов и агентов</td>
              <td className="px-4 py-2.5 text-emerald-400">Разрешено</td>
              <td className="px-4 py-2.5 text-red-400">Запрещено</td>
              <td className="px-4 py-2.5 text-red-400">Запрещено</td>
            </tr>
            <tr>
              <td className="px-4 py-2.5">Межсерверная передача файлов и ФМ</td>
              <td className="px-4 py-2.5 text-emerald-400">Разрешено</td>
              <td className="px-4 py-2.5 text-emerald-400">Разрешено</td>
              <td className="px-4 py-2.5 text-red-400">Запрещено</td>
            </tr>
            <tr>
              <td className="px-4 py-2.5">Удалённое выполнение команд</td>
              <td className="px-4 py-2.5 text-emerald-400">Разрешено</td>
              <td className="px-4 py-2.5 text-amber-400">Ограничено (диагностика)</td>
              <td className="px-4 py-2.5 text-red-400">Запрещено</td>
            </tr>
            <tr>
              <td className="px-4 py-2.5">Управление пользователями и журнал аудита</td>
              <td className="px-4 py-2.5 text-emerald-400">Полный доступ</td>
              <td className="px-4 py-2.5 text-red-400">Запрещено</td>
              <td className="px-4 py-2.5 text-red-400">Запрещено</td>
            </tr>
          </tbody>
        </table>
      </div>

      {/* Add User */}
      <form
        onSubmit={createUser}
        className="flex flex-wrap items-end gap-3 rounded-xl border border-slate-700/70 bg-[#1B2336] p-4"
      >
        <div>
          <label className="mb-1 block text-xs text-slate-300">Логин</label>
          <input
            type="text"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            className="rounded-lg border border-slate-600 bg-[#0F172A] px-3 py-1.5 text-sm text-slate-100"
            required
          />
        </div>
        <div>
          <label className="mb-1 block text-xs text-slate-300">Пароль</label>
          <input
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            className="rounded-lg border border-slate-600 bg-[#0F172A] px-3 py-1.5 text-sm text-slate-100"
            required
          />
        </div>
        <div>
          <label className="mb-1 block text-xs text-slate-300">Роль</label>
          <select
            value={role}
            onChange={(e) => setRole(e.target.value as UserRole)}
            className="rounded-lg border border-slate-600 bg-[#0F172A] px-3 py-1.5 text-sm text-slate-100"
          >
            <option value="Administrator">Administrator</option>
            <option value="Operator">Operator</option>
            <option value="Viewer">Viewer</option>
          </select>
        </div>
        <button
          type="submit"
          className="flex cursor-pointer items-center gap-1.5 rounded-lg bg-[#22C55E] px-4 py-2 text-xs font-semibold text-slate-950"
        >
          <UserPlus className="h-4 w-4" />
          Создать пользователя
        </button>
      </form>

      <div className="overflow-hidden rounded-xl border border-slate-700/70 bg-[#1B2336]">
        <table className="w-full text-left text-xs">
          <thead>
            <tr className="border-b border-slate-700 bg-[#272F42]/50 text-slate-400">
              <th className="px-4 py-2.5">Пользователь</th>
              <th className="px-4 py-2.5">Роль</th>
              <th className="px-4 py-2.5">Статус</th>
              <th className="px-4 py-2.5">Последний вход</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-800">
            {users.map((u) => (
              <tr key={u.id}>
                <td className="px-4 py-2.5 font-medium text-slate-200">{u.username}</td>
                <td className="px-4 py-2.5">
                  <div className="inline-flex items-center gap-1.5">
                    <Shield className="h-3.5 w-3.5 text-emerald-400" />
                    <select
                      value={u.role}
                      onChange={(e) => updateUser(u.id, { role: e.target.value as UserRole })}
                      className="rounded border border-slate-700 bg-[#0F172A] px-2 py-1 text-xs text-slate-200"
                    >
                      <option value="Administrator">Administrator</option>
                      <option value="Operator">Operator</option>
                      <option value="Viewer">Viewer</option>
                    </select>
                  </div>
                </td>
                <td className="px-4 py-2.5">
                  <button
                    type="button"
                    onClick={() => updateUser(u.id, { is_active: !u.is_active })}
                    className={`cursor-pointer rounded-full px-2.5 py-0.5 text-xs font-medium ${
                      u.is_active ? 'bg-emerald-500/15 text-emerald-400' : 'bg-red-500/15 text-red-400'
                    }`}
                  >
                    {u.is_active ? 'Активен' : 'Отключён'}
                  </button>
                </td>
                <td className="px-4 py-2.5 font-mono text-slate-400">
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

export const AuditLogsView: React.FC = () => {
  const [logs, setLogs] = useState<AuditLogItem[]>([]);
  useEffect(() => {
    apiFetch<AuditLogItem[]>('/api/audit-logs').then(setLogs);
  }, []);

  return (
    <div className="space-y-4">
      <div>
        <h2 className="text-xl font-semibold text-slate-100">Централизованный журнал аудита (audit_logs)</h2>
        <p className="text-sm text-slate-400">Хронологический реестр всех действий пользователей и событий безопасности</p>
      </div>

      <div className="overflow-x-auto rounded-xl border border-slate-700/70 bg-[#1B2336]">
        <table className="w-full text-left text-xs">
          <thead>
            <tr className="border-b border-slate-700 bg-[#272F42]/50 text-slate-400">
              <th className="px-4 py-2.5">Время</th>
              <th className="px-4 py-2.5">Пользователь</th>
              <th className="px-4 py-2.5">Операция</th>
              <th className="px-4 py-2.5">Узел / Объект</th>
              <th className="px-4 py-2.5">Детали</th>
              <th className="px-4 py-2.5">Результат</th>
              <th className="px-4 py-2.5">IP-адрес</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-800">
            {logs.map((l) => (
              <tr key={l.id}>
                <td className="px-4 py-2.5 font-mono text-slate-400">
                  {new Date(l.created_at).toLocaleString('ru-RU')}
                </td>
                <td className="px-4 py-2.5 font-medium text-slate-200">{l.username}</td>
                <td className="px-4 py-2.5 font-mono text-emerald-400">{l.action}</td>
                <td className="px-4 py-2.5 text-slate-300">{l.target_name || '—'}</td>
                <td className="max-w-xs truncate px-4 py-2.5 font-mono text-slate-400" title={l.details}>
                  {l.details}
                </td>
                <td className="px-4 py-2.5">
                  <span
                    className={`rounded-full px-2 py-0.5 text-xs ${
                      l.result === 'success'
                        ? 'bg-emerald-500/15 text-emerald-400'
                        : 'bg-red-500/15 text-red-400'
                    }`}
                  >
                    {l.result}
                  </span>
                </td>
                <td className="px-4 py-2.5 font-mono text-slate-400">{l.ip_address}</td>
              </tr>
            ))}
            {logs.length === 0 && (
              <tr>
                <td colSpan={7} className="px-4 py-8 text-center text-slate-500">
                  <ScrollText className="mx-auto mb-2 h-6 w-6 opacity-40" />
                  Записи аудита отсутствуют
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
};
