import { useId, useState, type PointerEvent } from 'react';
import { Maximize2, X } from 'lucide-react';
import { Dialog } from './Dialog';
import type { MetricPoint, TelemetryPayload } from '../types';

export type MetricKey = 'cpu' | 'ram' | 'disk' | 'net' | 'disk_io' | 'load'
  | 'net_rx' | 'net_tx' | 'disk_read' | 'disk_write' | 'processes';
type Series = {
  label: string;
  unit: string;
  color: string;
  peak?: 'cpu_peak' | 'mem_peak' | 'disk_peak' | 'net_peak' | 'disk_io_peak' | 'load_peak';
  value: (point: MetricPoint | TelemetryPayload) => number;
};
export const METRICS: Record<MetricKey, Series> = {
  cpu: { label: 'Загрузка CPU', unit: '%', color: 'var(--chart-cpu)', peak: 'cpu_peak', value: p => p.cpu_percent },
  ram: { label: 'Использование RAM', unit: '%', color: 'var(--chart-ram)', peak: 'mem_peak', value: p => p.mem_percent },
  disk: { label: 'Занятость диска', unit: '%', color: 'var(--chart-disk)', peak: 'disk_peak', value: p => p.disk_percent },
  net: { label: 'Сетевой трафик', unit: 'МБ/с', color: 'var(--chart-net)', peak: 'net_peak', value: p => p.net_rx_mbps + p.net_tx_mbps },
  disk_io: { label: 'Дисковый ввод и вывод', unit: 'МБ/с', color: 'var(--chart-io)', peak: 'disk_io_peak', value: p => p.disk_read_mbps + p.disk_write_mbps },
  load: { label: 'Средняя нагрузка за минуту', unit: '', color: 'var(--chart-load)', peak: 'load_peak', value: p => p.load_avg_1 },
  net_rx: { label: 'Входящий трафик', unit: 'МБ/с', color: 'var(--chart-net)', value: p => p.net_rx_mbps },
  net_tx: { label: 'Исходящий трафик', unit: 'МБ/с', color: 'var(--chart-ram)', value: p => p.net_tx_mbps },
  disk_read: { label: 'Чтение с диска', unit: 'МБ/с', color: 'var(--chart-disk)', value: p => p.disk_read_mbps },
  disk_write: { label: 'Запись на диск', unit: 'МБ/с', color: 'var(--chart-io)', value: p => p.disk_write_mbps },
  processes: { label: 'Число процессов', unit: '', color: 'var(--chart-cpu)', value: p => p.process_count },
};

export interface ChartProps {
  metric: MetricKey;
  history: MetricPoint[];
  period?: number;
  serverName?: string;
  subtitle?: string;
  current?: number;
  onRemove?: () => void;
}

const time = (ms: number) => new Date(ms).toLocaleTimeString('ru-RU');
const dayTime = new Intl.DateTimeFormat('ru-RU', { day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' });

const axisNumber = new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 3 });
const percentNumber = new Intl.NumberFormat('ru-RU', { minimumFractionDigits: 1, maximumFractionDigits: 1 });
const decimalNumber = new Intl.NumberFormat('ru-RU', { minimumFractionDigits: 2, maximumFractionDigits: 2 });
const levels = [1, 0.75, 0.5, 0.25, 0];

// Keep zero visible and round the upper bound up to a readable interval.
function upperBound(peak: number, unit: string) {
  const target = Math.max(peak, unit === '%' ? 10 : 0.04);
  const magnitude = 10 ** Math.floor(Math.log10(target));
  const factor = [1, 2, 4, 6, 8, 10].find(n => n * magnitude >= target) ?? 10;
  return factor * magnitude;
}

export function SparkChart(props: ChartProps) {
  const [expanded, setExpanded] = useState(false);
  const label = METRICS[props.metric].label;
  const title = props.serverName ? props.serverName + ' · ' + label : label;
  const close = () => setExpanded(false);
  return (
    <>
      <ChartCard {...props} title={title} onExpand={() => setExpanded(true)} />
      {expanded && (
        <Dialog label={title} onClose={close}>
          <ChartCard {...props} title={title} onClose={close} />
        </Dialog>
      )}
    </>
  );
}

interface ChartCardProps extends ChartProps {
  title: string;
  onExpand?: () => void;
  onClose?: () => void;
}

function ChartCard({ metric, history, period, title, subtitle, current, onRemove, onExpand, onClose }: ChartCardProps) {
  const gradient = useId();
  const [cursor, setCursor] = useState<number | null>(null);
  const meta = METRICS[metric];
  const number = metric === 'processes' ? axisNumber : meta.unit === '%' ? percentNumber : decimalNumber;
  const format = (n: number) => number.format(n) + (meta.unit ? ' ' + meta.unit : '');
  const points = history.map(p => ({
    at: Date.parse(p.recorded_at), until: Date.parse(p.last_recorded_at || p.recorded_at),
    value: meta.value(p), peak: (meta.peak && p[meta.peak]) ?? meta.value(p), count: p.sample_count ?? 1,
  })).filter(p => Number.isFinite(p.at) && Number.isFinite(p.value));
  const count = points.reduce((n, p) => n + p.count, 0);
  const average = count ? points.reduce((n, p) => n + p.value * p.count, 0) / count : 0;
  const peak = Math.max(0, ...points.map(p => p.peak));
  const ceiling = upperBound(peak, meta.unit);
  const end = history[0]?.range_end ? Date.parse(history[0].range_end) : points.at(-1)?.until ?? 0;
  const start = period ? end - period * 1000 : points[0]?.at ?? 0;
  const tick = new Date(start).toDateString() === new Date(end).toDateString() ? time : dayTime.format;
  const gap = Math.max(6000, (history[0]?.bucket_seconds ?? 0) * 1500);
  const x = (ms: number) => end > start ? 1 + (ms - start) / (end - start) * 98 : 50;
  const y = (v: number) => 95 - Math.min(1, v / ceiling) * 90;
  const peaks = points.filter(p => p.count > 1 && y(p.value) - y(p.peak) > 1)
    .map(p => 'M' + x(p.at).toFixed(3) + ',' + y(p.value).toFixed(2) + 'V' + y(p.peak).toFixed(2)).join(' ');
  const groups: (typeof points)[] = [];
  points.forEach((point, i) => {
    if (!i || point.at - points[i-1].until > gap) groups.push([]);
    groups[groups.length - 1].push(point);
  });
  const selected = cursor === null || !count ? null : points.reduce((a, b) =>
    Math.abs(x(a.at) - cursor) < Math.abs(x(b.at) - cursor) ? a : b);
  const pointAt = (event: PointerEvent<HTMLDivElement>) => {
    const rect = event.currentTarget.getBoundingClientRect();
    setCursor((event.clientX - rect.left) / rect.width * 100);
  };
  return (
    <div className="metric-chart">
      <div className="metric-heading">
        <div className="min-w-0 [overflow-wrap:anywhere]">
          <div className="text-base font-semibold">{title}</div>
          {subtitle && <div className="text-[13px] text-[var(--text-muted)]">{subtitle}</div>}
        </div>
        <strong>{current == null ? '—' : format(current)}</strong>
        <div className="metric-actions flex">
          {onClose ? (
            <button type="button" className="icon-btn" onClick={onClose} aria-label="Закрыть график"><X /></button>
          ) : (
            <>
              {!!count && <button type="button" className="icon-btn" onClick={onExpand} title="Развернуть график"
                aria-haspopup="dialog" aria-label={'Развернуть график ' + title}><Maximize2 /></button>}
              {onRemove && <button type="button" className="icon-btn" onClick={onRemove} title="Убрать график"
                aria-label={'Убрать график ' + title}><X /></button>}
            </>
          )}
        </div>
      </div>
      {!count ? <div className="grid h-36 place-items-center text-[var(--text-muted)]">Нет данных</div> : (
        <>
          <div className="metric-plot">
            <div className="metric-scale" aria-hidden="true">
              {levels.map(level => <span key={level}>{axisNumber.format(ceiling * level)}{meta.unit === '%' && '%'}</span>)}
            </div>
            <div className="relative" onPointerDown={pointAt} onPointerMove={pointAt}
              onPointerCancel={() => setCursor(null)}
              onPointerLeave={e => { if (e.pointerType !== 'touch') setCursor(null); }}>
              <svg viewBox="0 0 100 100" preserveAspectRatio="none" role="img"
                aria-label={title + ', от ' + tick(start) + ' до ' + tick(end)}>
                <defs>
                  <linearGradient id={gradient} x1="0" x2="0" y1="0" y2="1">
                    <stop offset="0%" stopColor={meta.color} stopOpacity=".20" />
                    <stop offset="100%" stopColor={meta.color} stopOpacity=".02" />
                  </linearGradient>
                </defs>
                {levels.map(level => <line key={level} x1="1" x2="99" y1={y(ceiling * level)} y2={y(ceiling * level)}
                  stroke="var(--grid-line)" strokeDasharray="3 4" vectorEffect="non-scaling-stroke" />)}
                {peaks && <path d={peaks} stroke={meta.color} strokeOpacity=".45" vectorEffect="non-scaling-stroke" />}
                {groups.map((segment, i) => {
                  const line = segment.map(p => x(p.at).toFixed(3) + ',' + y(p.value).toFixed(2)).join(' L ');
                  return <g key={i}>
                    <path d={'M '+line+' L '+x(segment[segment.length-1].at)+',95 L '+x(segment[0].at)+',95 Z'} fill={'url(#'+gradient+')'} />
                    <path d={'M '+line+(segment.length === 1 ? ' h0.01' : '')} fill="none" stroke={meta.color}
                      strokeWidth={segment.length === 1 ? 6 : 2} strokeLinecap="round" strokeLinejoin="round" vectorEffect="non-scaling-stroke" />
                  </g>;
                })}
                {selected && <line x1={x(selected.at)} x2={x(selected.at)} y1="2" y2="98" stroke={meta.color} vectorEffect="non-scaling-stroke" />}
              </svg>
              {selected && <div className="pointer-events-none absolute top-0 rounded-md bg-[var(--text-primary)] px-3 py-1.5 text-sm text-[var(--bg-canvas)]"
                style={x(selected.at) < 50 ? { right: 0 } : { left: 0 }}>
                {tick(selected.at)} · {format(selected.value)}
                {selected.count > 1 && <div>Пик {format(selected.peak)}</div>}
              </div>}
            </div>
            <div className="metric-time">
              <span>{tick(start)}</span>
              <span>{end > start ? tick((start + end) / 2) : ''}</span>
              <span>{tick(end)}</span>
            </div>
          </div>
          <div className="metric-stats">
            <span>Среднее <b>{format(average)}</b></span><span>Пик <b>{format(peak)}</b></span>
          </div>
        </>
      )}
    </div>
  );
}
