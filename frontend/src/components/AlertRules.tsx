import { useState } from 'react';
import { apiFetch } from '../api';

const metrics = { cpu: 'CPU', ram: 'Память', disk: 'Каждый раздел диска' };
type Rule = { metric: keyof typeof metrics; threshold: number; recovery: number; delay_sec: number };
type Rules = Record<string, Rule>;

export function AlertRules({ serverId }: {serverId:number}) {
  const [rules, setRules] = useState<Rules>();
  const [feedback, setFeedback] = useState('');
  const [saving, setSaving] = useState(false);
  const url = '/api/servers/' + serverId + '/rules';

  const save = async (rule:Rule) => {
    setFeedback('');
    setSaving(true);
    try {
      const current = await apiFetch<Rule>(url, { method:'PUT', body:JSON.stringify(rule) });
      setRules(old => ({ ...old, [current.metric]: current }));
      setFeedback(metrics[current.metric] + ' · настройки сохранены');
    } catch (e) { setFeedback(e instanceof Error ? e.message : 'Ошибка сохранения'); }
    finally { setSaving(false); }
  };

  return <details className="rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-4"
    onToggle={event => {
      if (event.currentTarget.open && !rules) {
        setFeedback('');
        apiFetch<Rules>(url).then(setRules).catch(() => setFeedback('Ошибка загрузки порогов'));
      }
    }}>
    <summary className="cursor-pointer font-semibold">Пороги оповещений</summary>
    {rules && Object.values(rules).map(rule => (
      <form key={rule.metric} className="mt-4 flex flex-wrap items-end gap-3 border-t border-[var(--border-subtle)] pt-3 text-sm"
        onSubmit={event => {
          event.preventDefault();
          const fields = new FormData(event.currentTarget);
          void save({ metric:rule.metric, threshold:Number(fields.get('threshold')), recovery:Number(fields.get('recovery')), delay_sec:Number(fields.get('delay_sec')) });
        }}>
        <strong className="w-40 py-2">{metrics[rule.metric]}</strong>
        {([['threshold','Выше, %'],['delay_sec','Длительность, с'],['recovery','Восстановление до, %']] as const).map(([field,label]) =>
          <label key={field} className="grid gap-1 text-[var(--text-secondary)]">
            {label}
            <input className="w-32 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] p-2 text-[var(--text-primary)]"
              name={field} type="number" defaultValue={rule[field]} min={field==='threshold'?0.1:0}
              max={field==='delay_sec'?3600:100} step={field==='delay_sec'?1:0.1} required />
          </label>
        )}
        <button type="submit" className="soft-btn" disabled={saving}>Сохранить</button>
      </form>
    ))}
    {feedback && <p className="mt-3 text-sm" role="status">{feedback}</p>}
  </details>;
}
