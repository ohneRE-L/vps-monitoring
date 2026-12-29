import { useState, type ReactNode } from 'react';
import { ArrowLeft, ArrowRight, Check, Columns2, GripVertical, MoveHorizontal, Settings2 } from 'lucide-react';
import { METRICS, SparkChart, type ChartProps } from './SparkChart';

type Layout = { columns: number; order: string[]; wide: string[] };
type BoardProps = {
  storageKey: string;
  title: ReactNode;
  charts: (ChartProps & { id: string })[];
  children?: ReactNode;
};

function readLayout(key: string): Layout {
  try {
    const saved = JSON.parse(localStorage.getItem(key) ?? 'null');
    if (Array.isArray(saved?.order) && Array.isArray(saved.wide) &&
      Number.isInteger(saved.columns) && saved.columns >= 0 && saved.columns <= 6) return saved;
  } catch { /* Storage may be unavailable. */ }
  return { columns: 0, order: [], wide: [] };
}

export function ChartBoard({ storageKey, title, charts, children }: BoardProps) {
  const [layout, setLayout] = useState(() => readLayout(storageKey));
  const [editing, setEditing] = useState(false);
  const [dragging, setDragging] = useState<string>();
  const [target, setTarget] = useState<string>();
  const [saveFailed, setSaveFailed] = useState(false);
  const rank = new Map(layout.order.map((id, index) => [id, index]));
  // Preserve the insertion order of pins created since the last rearrangement.
  const ordered = [...charts].sort((a, b) => (rank.get(a.id) ?? rank.size) - (rank.get(b.id) ?? rank.size));
  const ids = ordered.map(chart => chart.id);

  const save = (changes: Partial<Layout>) => {
    const next = { ...layout, order: ids, wide: layout.wide.filter(id => ids.includes(id)), ...changes };
    setLayout(next);
    try {
      localStorage.setItem(storageKey, JSON.stringify(next));
      setSaveFailed(false);
    } catch { setSaveFailed(true); }
  };
  const move = (from: number, to: number) => {
    if (from < 0 || from === to || to < 0 || to >= ids.length) return;
    const order = [...ids];
    const [moved] = order.splice(from, 1);
    order.splice(to, 0, moved);
    save({ order });
    requestAnimationFrame(() => document.getElementById('chart-' + moved)?.scrollIntoView({ block: 'nearest' }));
  };
  const endDrag = () => {
    setDragging(undefined);
    setTarget(undefined);
  };
  const adjustable = ordered.length > 1;
  return (
    <section className={ordered.length ? 'chart-board' : undefined}>
      <div className="chart-toolbar">
        {ordered.length > 0 && <h2 className="flex items-center gap-2 text-base font-semibold">{title}</h2>}
        <div className="chart-controls">
          {adjustable && (
            <label className="chart-columns">
              <Columns2 size={16} />
              <select aria-label="Графиков в ряду" value={layout.columns} onChange={event => save({ columns: Number(event.target.value) })}>
                <option value={0}>Авто</option>
                <option value={1}>На всю ширину</option>
                {[2, 3, 4, 5, 6].map(n => <option key={n} value={n}>До {n} в ряд</option>)}
              </select>
            </label>
          )}
          {adjustable && <button type="button" className={editing ? 'primary-btn' : 'soft-btn'} aria-pressed={editing}
            onClick={() => { endDrag(); setEditing(!editing); }}>
            {editing ? <><Check size={16} />Готово</> : <><Settings2 size={16} />Расставить</>}
          </button>}
          {children}
        </div>
      </div>
      {saveFailed && <p role="alert" className="data-error">Браузер не сохранил расположение графиков.</p>}
      {!!ordered.length && <div className="telemetry-grid">
        {ordered.map(({id, ...chart}, index) => {
          const wide = layout.wide.includes(id);
          const label = [chart.serverName, METRICS[chart.metric].label].filter(Boolean).join(' · ');
          const basis = wide ? '100%' : layout.columns
            ? 'max(18rem, calc((100% + 1rem) / ' + layout.columns + ' - 1rem))' : undefined;
          return (
            <div key={id} id={'chart-' + id} className="chart-cell" style={{ flexBasis: basis }}
              data-dragging={dragging === id} data-target={target === id && dragging !== id}
              onDragOver={event => {
                if (!dragging) return;
                event.preventDefault();
                event.dataTransfer.dropEffect = 'move';
                setTarget(id);
              }}
              onDrop={event => {
                if (!dragging) return;
                event.preventDefault();
                move(ids.indexOf(dragging), index);
                endDrag();
              }}>
              {editing && adjustable && <div className="chart-position" role="group" aria-label={'Расположение графика ' + label}>
                <div className="chart-grip" title="Перетащите на место другого графика" draggable
                  onDragStart={event => {
                    event.dataTransfer.effectAllowed = 'move';
                    event.dataTransfer.setData('text/plain', id);
                    setDragging(id);
                  }} onDragEnd={endDrag}>
                  <GripVertical size={18} /> {index + 1}
                </div>
                {layout.columns !== 1 && <button type="button" className="chart-span" aria-pressed={wide}
                  onClick={() => save({wide: wide ? layout.wide.filter(key => key !== id) : [...layout.wide, id]})}>
                  <MoveHorizontal size={16} /> {wide ? 'В сетку' : 'На всю ширину'}
                </button>}
                <button type="button" className="icon-btn" title="Переместить раньше" aria-label={'Переместить раньше ' + label}
                  disabled={index === 0} onClick={() => move(index, index - 1)}><ArrowLeft /></button>
                <button type="button" className="icon-btn" title="Переместить позже" aria-label={'Переместить позже ' + label}
                  disabled={index === ordered.length - 1} onClick={() => move(index, index + 1)}><ArrowRight /></button>
              </div>}
              <SparkChart {...chart} />
            </div>
          );
        })}
      </div>}
    </section>
  );
}
