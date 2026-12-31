import { useEffect, useState } from 'react';
import { X } from 'lucide-react';
import { apiFetch, formatUptime } from '../api';
import type { AlertItem, AuthUser, MetricPoint, NetworkCheck, TelemetryPayload } from '../types';
import { Dialog } from './Dialog';
import { SparkChart } from './SparkChart';

type IncidentData = AlertItem & {
  acknowledged_at: string | null;
  acknowledged_by: string | null;
  resolved_at: string | null;
  history: MetricPoint[];
  snapshot: { telemetry: TelemetryPayload | null; checks: NetworkCheck[] } | null;
  services: string[];
  actions: { created_at: string; username: string; details: string; result: string }[];
};
type Response = { exit_code: number; duration_ms: number; stdout: string; stderr: string; error?: string };
const date = (value:string) => new Date(value).toLocaleString('ru-RU');
const actions = {status:'Состояние', start:'Запустить', stop:'Остановить', restart:'Перезапустить'};

export function Incident({ id, user, close, refresh }: {
  id: number; user: AuthUser; close: () => void; refresh: () => void;
}) {
  const [data, setData] = useState<IncidentData>();
  const [error, setError] = useState('');
  const [service, setService] = useState('');
  const [busy, setBusy] = useState(false);
  const [reply, setReply] = useState<Response>();
  const [revision, setRevision] = useState(0);
  const url = '/api/alerts/' + id;
  useEffect(() => {
    const controller = new AbortController();
    let timer: number;
    const load = async () => {
      try {
        const next = await apiFetch<IncidentData>(url, {signal: controller.signal});
        if (controller.signal.aborted) return;
        setData(next);
        setService(current => next.services.includes(current) ? current : next.services[0] ?? '');
        if (next.resolved_at) return;
      } catch {
        if (!controller.signal.aborted) setError('Не удалось обновить инцидент');
      }
      if (!controller.signal.aborted) timer = window.setTimeout(load, 5000);
    };
    void load();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [url, revision]);

  const run = async (action: keyof typeof actions | 'ack') => {
    if (!data || busy) return;
    setError('');
    setBusy(true);
    try {
      if (action === 'ack') {
        await apiFetch(url+'/ack',{method:'POST'});
        refresh();
      } else {
        const send = (confirmation?:string) => apiFetch<Response>(url+'/service', {
          method: 'POST', body: JSON.stringify({service, action, confirmation}),
        });
        setReply(undefined);
        try {
          setReply(await send());
        } catch (err) {
          const token = (err as {confirmation?:string}).confirmation;
          if (!token) throw err;
          if (!confirm(`${actions[action]} службу «${service}» на сервере «${data.server_name}»?`)) return;
          setReply(await send(token));
        }
      }
      setRevision(n => n+1);
    } catch (e) { setError(e instanceof Error ? e.message : 'Ошибка операции'); }
    finally { setBusy(false); }
  };

  const timeMs = data ? Date.parse(data.resolved_at ?? new Date().toISOString()) - Date.parse(data.created_at) : 0;
  const snapshot = data?.snapshot;
  const processes = snapshot?.telemetry?.top_processes ?? [];
  const metrics = data?.rule_name?.startsWith('low_disk') ? ['disk','cpu','ram'] as const : ['cpu','ram','disk'] as const;
  return (
    <Dialog label="Инцидент" onClose={close}>
      <section className="incident-detail space-y-4 p-4 sm:p-6 [overflow-wrap:anywhere]">
        <header className="flex items-start justify-between gap-3">
          <div>
            <h2 className="text-xl font-semibold">Инцидент №{id} {data && '· ' + data.server_name}</h2>
            {data && <p className="mt-1 text-[var(--text-secondary)]">{data.message}</p>}
          </div>
          <button className="icon-btn shrink-0" aria-label="Закрыть инцидент" onClick={close}><X /></button>
        </header>
        {error && <div role="alert" className="data-error">{error}</div>}
        {!data && !error && <p>Загрузка…</p>}
        {data && <>
          <div className="flex flex-wrap items-center gap-x-6 gap-y-2 text-sm tabular-nums">
            <span>Начало {date(data.created_at)}</span>
            {data.acknowledged_at && <span>Квитировал {data.acknowledged_by} · {date(data.acknowledged_at)}</span>}
            <span className={data.resolved_at ? 'text-[var(--status-ok)]' : 'text-[var(--status-warn)]'}>
              {data.resolved_at ? 'Восстановление ' + date(data.resolved_at) : 'Инцидент открыт'} · {formatUptime(Math.max(0, Math.round(timeMs / 1000)))}
            </span>
            {data.status === 'active' && user.role !== 'Viewer' &&
              <button className="soft-btn" disabled={busy} onClick={() => run('ack')}>Квитировать</button>}
          </div>
          <h3 className="font-semibold">Метрики за 5 минут до и после начала</h3>
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
            {metrics.map(metric => <SparkChart key={metric} metric={metric} history={data.history}
              subtitle={metric === 'disk' ? (data.rule_name?.startsWith('low_disk_') ? 'Раздел из инцидента' : 'Основной диск') : undefined} />)}
          </div>
          <div className="grid gap-4 sm:grid-cols-2">
            <div>
              <h3 className="mb-2 font-semibold">Процессы при открытии</h3>
              {processes.length ? processes.map(p => (
                <div key={p.pid} className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] py-2 text-sm">
                  <span>{p.name} · PID {p.pid}</span>
                  <span className="tabular-nums">{p.cpu_percent.toFixed(1)}% CPU · {p.mem_mb.toFixed(1)} МБ</span>
                </div>
              )) : <p className="text-sm text-[var(--text-muted)]">Снимок недоступен</p>}
            </div>
            <div>
              <h3 className="mb-2 font-semibold">Проверки при открытии</h3>
              {snapshot?.checks?.length ? snapshot.checks.map((c,i) => (
                <div key={i} className="flex flex-wrap justify-between gap-2 border-b border-[var(--border-subtle)] py-2 text-sm">
                  <span>{c.target}</span>
                  <span>{c.status === 'ok' ? 'Доступен' : c.status === 'unknown' ? 'Ожидание' : 'Сбой'} · {c.latency_ms.toFixed(0)} мс</span>
                </div>
              )) : <p className="text-sm text-[var(--text-muted)]">Нет результатов</p>}
            </div>
          </div>
          {!data.resolved_at && user.role !== 'Viewer' && <section className="space-y-2">
            <h3 className="font-semibold">Службы systemd</h3>
            {data.services.length ? <div className="flex flex-wrap gap-2">
              <select className="soft-btn max-w-full" value={service} aria-label="Служба" disabled={busy}
                onChange={event => {setService(event.target.value); setReply(undefined);}}>
                {data.services.map(name => <option key={name}>{name}</option>)}
              </select>
              {(Object.keys(actions) as (keyof typeof actions)[]).filter(a => a === 'status' || user.role === 'Administrator')
                .map(a => <button key={a} className="soft-btn" disabled={busy || !service} onClick={() => run(a)}>{actions[a]}</button>)}
            </div> : <p className="text-sm text-[var(--text-muted)]">Добавьте проверку службы в деталях сервера</p>}
          </section>}
          {reply && <pre className="max-h-60 overflow-auto whitespace-pre-wrap rounded-lg bg-[var(--bg-term)] p-3 text-sm text-[var(--text-term)]">
            exit={reply.exit_code} · {reply.duration_ms} мс{'\n'}{reply.stdout}{reply.stderr}{reply.error}
          </pre>}
          {data.actions.length > 0 && <section>
            <h3 className="font-semibold">Действия по инциденту</h3>
            {data.actions.map((a,i) => <p key={i} className="py-2 text-sm">
              {date(a.created_at)} · {a.username} · {a.details} · {a.result === 'success' ? 'Выполнено' : a.result === 'started' ? 'Начато' : a.result === 'unknown' ? 'Результат неизвестен' : 'Ошибка'}
            </p>)}
          </section>}
        </>}
      </section>
    </Dialog>
  );
}
