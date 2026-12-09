import React from 'react';
import { X } from 'lucide-react';

interface SparkChartProps {
  title: string;
  subtitle?: string;
  valueLabel: string;
  data: number[];
  maxVal?: number;
  color: string;
  unit?: string;
  onRemove?: () => void;
}

export const SparkChart: React.FC<SparkChartProps> = ({
  title,
  subtitle,
  valueLabel,
  data,
  maxVal = 100,
  color,
  unit = '%',
  onRemove,
}) => {
  const width = 320;
  const height = 96;
  const pad = 4;

  const safeData = data.length > 1 ? data : [0, ...(data.length === 1 ? data : [0])];
  const peak = Math.max(maxVal, ...safeData, 1);

  const points = safeData.map((val, idx) => {
    const x = pad + (idx / (safeData.length - 1)) * (width - pad * 2);
    const y = height - pad - (Math.min(val, peak) / peak) * (height - pad * 2);
    return `${x.toFixed(1)},${y.toFixed(1)}`;
  });

  const linePath = `M ${points.join(' L ')}`;
  const areaPath = `${linePath} L ${(width - pad).toFixed(1)},${height - pad} L ${pad},${height - pad} Z`;
  const gradId = `grad-${title.replace(/\W+/g, '')}-${Math.random().toString(36).slice(2, 6)}`;

  const avg = safeData.reduce((a, b) => a + b, 0) / safeData.length;
  const maxSeen = Math.max(...safeData);

  return (
    <div className="rounded-xl border border-slate-700/70 bg-[#1B2336] p-4">
      <div className="mb-3 flex items-start justify-between gap-2">
        <div className="min-w-0">
          <div className="truncate text-xs font-medium tracking-wide text-slate-400 uppercase">{title}</div>
          {subtitle && <div className="truncate text-[11px] text-slate-500">{subtitle}</div>}
        </div>
        <div className="flex items-center gap-2 shrink-0">
          <span className="font-mono text-lg font-semibold tabular-nums text-slate-100">{valueLabel}</span>
          {onRemove && (
            <button
              type="button"
              onClick={onRemove}
              title="Убрать график с главного экрана"
              className="cursor-pointer rounded p-1 text-slate-500 transition hover:bg-slate-700/70 hover:text-red-400"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          )}
        </div>
      </div>
      <svg viewBox={`0 0 ${width} ${height}`} className="h-24 w-full overflow-visible" role="img" aria-label={title}>
        <defs>
          <linearGradient id={gradId} x1="0" x2="0" y1="0" y2="1">
            <stop offset="0%" stopColor={color} stopOpacity="0.28" />
            <stop offset="100%" stopColor={color} stopOpacity="0.01" />
          </linearGradient>
        </defs>
        <line x1={pad} y1={height / 2} x2={width - pad} y2={height / 2} stroke="#334155" strokeDasharray="3 3" strokeWidth="1" />
        <path d={areaPath} fill={`url(#${gradId})`} />
        <path d={linePath} fill="none" stroke={color} strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
      <div className="mt-2 flex items-center justify-between text-xs text-slate-400 tabular-nums">
        <span>Средн.: {avg.toFixed(1)} {unit}</span>
        <span>Пик: {maxSeen.toFixed(1)} {unit}</span>
      </div>
    </div>
  );
};
