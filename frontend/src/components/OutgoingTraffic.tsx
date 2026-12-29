import { useEffect, useState } from 'react';
import { ArrowUpRight, ChevronDown, ChevronUp, Pin, X } from 'lucide-react';
import { apiFetch } from '../api';

interface Destination {
  ip: string;
  tcp: number;
  udp: number;
  other: number;
}

interface TrafficSnapshot {
  status: string;
  platform: string;
  seconds: number;
  total_bytes: number;
  remaining_bytes: number;
  dropped: number;
  destinations: Destination[];
}

const periods = [1, 5, 15];
const previewCount = 6;
const units = ['Б', 'КиБ', 'МиБ', 'ГиБ', 'ТиБ'];
const decimal = new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 1 });

function size(bytes: number) {
  if (bytes > 0 && bytes < 0.1) return '<0,1 Б';
  const unit = Math.min(units.length - 1, Math.floor(Math.log2(Math.max(1, bytes)) / 10));
  return decimal.format(bytes / 1024 ** unit) + ' ' + units[unit];
}

function duration(seconds: number) {
  return [seconds >= 60 && Math.floor(seconds / 60) + ' мин', seconds % 60 > 0 && seconds % 60 + ' с'].filter(Boolean).join(' ');
}

const notices: Record<string, string> = {
  starting: 'Ожидание данных от агента…',
  offline: 'Нет связи с агентом. Данные появятся после подключения.',
  disabled: 'Учёт по адресам отключён в настройках агента.',
  upgrade: 'Обновите агент на этом сервере до версии 1.1 или новее для учёта по адресам.',
  unsupported: 'Учёт по адресам доступен для агентов Windows и Linux.',
  error: 'Агент не смог запустить учёт трафика. Подробности в журнале агента.',
  failed: 'Не удалось получить данные о трафике.',
};

function TrafficRow({ dest, bytes, total }: { dest?: Destination; bytes: number; total: number }) {
  const share = total ? 100 * bytes / total : 0;
  return (
    <li className="traffic-line">
      <span className={dest ? 'font-mono' : 'font-medium'}>{dest?.ip ?? 'Другие адреса'}</span>
      <span className="traffic-protocols">
        {dest && (['tcp', 'udp', 'other'] as const).map(protocol => dest[protocol] > 0 && (
          <span key={protocol}>
            <b>{protocol === 'other' ? 'Прочее' : protocol.toUpperCase()}</b> {size(dest[protocol])}
          </span>
        ))}
      </span>
      <strong title={bytes.toLocaleString('ru-RU') + ' Б'}>{size(bytes)}</strong>
      <span className="traffic-share">
        <span aria-hidden="true"><i style={{ width: share + '%' }} /></span>
        {share < 0.1 ? '<0,1' : decimal.format(share)}%
      </span>
    </li>
  );
}

const pinnedTrafficPrefix = 'infrapulse_pinned_traffic_';

export function readPinnedTraffic(userId: number): number[] {
  try {
    const raw = JSON.parse(localStorage.getItem(pinnedTrafficPrefix + userId) ?? '[]');
    if (!Array.isArray(raw)) return [];
    return [...new Set(raw.filter((id): id is number => Number.isInteger(id) && id > 0))];
  } catch {
    return [];
  }
}

export function writePinnedTraffic(userId: number, ids: number[]): boolean {
  try {
    localStorage.setItem(pinnedTrafficPrefix + userId, JSON.stringify([...new Set(ids)]));
    return true;
  } catch {
    return false;
  }
}

export function OutgoingTraffic({
  serverId,
  offline,
  paused,
  id = 'outgoing-traffic',
  serverName,
  onOpenServer,
  pinned,
  onTogglePin,
  onRemove,
}: {
  serverId: number;
  offline: boolean;
  paused: boolean;
  id?: string;
  serverName?: string;
  onOpenServer?: () => void;
  pinned?: boolean;
  onTogglePin?: () => void;
  onRemove?: () => void;
}) {
  const titleId = id + '-title';
  const [period, setPeriod] = useState(5);
  const [expanded, setExpanded] = useState(false);
  const [data, setData] = useState<TrafficSnapshot>();
  const [failed, setFailed] = useState(false);
  const [refresh, setRefresh] = useState(0);

  useEffect(() => {
    if (offline) { setData(undefined); return; }
    const controller = new AbortController();
    let timer: number;
    const load = async () => {
      try {
        const response = await apiFetch<TrafficSnapshot>('/api/servers/' + serverId + '/traffic?period=' + period + 'm', {
          signal: AbortSignal.any([controller.signal, AbortSignal.timeout(8000)]),
        });
        if (controller.signal.aborted) return;
        setData(response);
        setFailed(false);
      } catch {
        if (!controller.signal.aborted) setFailed(true);
      }
      if (!paused && !controller.signal.aborted) timer = window.setTimeout(load, 5000);
    };
    void load();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [serverId, offline, period, paused, refresh]);

  const status = offline ? 'offline' : failed ? 'failed' : data?.status ?? 'starting';
  const linux = data?.platform === 'linux';
  const rows = data?.destinations ?? [];
  const notice = status === 'permission'
    ? linux ? 'Для учёта трафика агенту требуется право CAP_NET_RAW в Linux.' : 'Для учёта трафика запустите агент Windows с правами администратора.'
    : notices[status] ?? notices.failed;
  return (
    <section id={id} className="traffic-panel" aria-labelledby={titleId} tabIndex={-1}>
      <div className="traffic-heading">
        <h2 id={titleId}>
          <ArrowUpRight size={19} />
          <span>Исходящий трафик</span>
          {serverName && (
            <>
              <span aria-hidden="true" className="text-[var(--text-muted)]">·</span>
              {onOpenServer ? (
                <button type="button" className="traffic-server" onClick={onOpenServer}>{serverName}</button>
              ) : (
                <span className="traffic-server">{serverName}</span>
              )}
            </>
          )}
        </h2>
        <div className="traffic-actions">
          <div className="traffic-period" role="group" aria-label="Период учёта трафика">
            {periods.map(value => (
              <button type="button" key={value} aria-pressed={period === value} onClick={() => {
                if (value === period) return;
                setData(undefined);
                setFailed(false);
                setPeriod(value);
                setExpanded(false);
              }}>{value} мин</button>
            ))}
          </div>
          {onTogglePin && (
            <button
              type="button"
              className="traffic-pin"
              aria-pressed={!!pinned}
              onClick={onTogglePin}
              title={pinned ? 'Убрать с главного экрана' : 'Закрепить на главном экране'}
            >
              <Pin />
              {pinned ? 'Закреплено' : 'Закрепить'}
            </button>
          )}
          {onRemove && (
            <button
              type="button"
              className="icon-btn"
              onClick={onRemove}
              aria-label={'Открепить исходящий трафик' + (serverName ? ' ' + serverName : '')}
              title="Убрать с главного экрана"
            >
              <X />
            </button>
          )}
        </div>
      </div>
      {status === 'ready' && data ? <>
        <div className="traffic-summary">
          <strong>{size(data.total_bytes)}</strong>
          <span>за {duration(data.seconds)}</span>
          <span className="traffic-rate">{size(data.total_bytes / Math.max(data.seconds, 1))}/с в среднем</span>
          {paused && <span>Пауза</span>}
        </div>
        {data.dropped > 0 && <p className="mb-3 text-[var(--status-warn)]" role="status">
          Данные неполные. Пропущено событий — {data.dropped.toLocaleString('ru-RU')}.
        </p>}
        {data.total_bytes > 0 ? <>
          <div className="traffic-line traffic-labels" aria-hidden="true">
            <span>IP назначения</span><span>По протоколам</span><span>Отправлено</span><span>Доля</span>
          </div>
          <ol aria-label="Получатели по объёму трафика">
            {rows.slice(0, expanded ? rows.length : previewCount).map(dest => (
              <TrafficRow key={dest.ip} dest={dest} bytes={dest.tcp + dest.udp + dest.other} total={data.total_bytes} />
            ))}
            {data.remaining_bytes > 0 && (expanded || rows.length <= previewCount) &&
              <TrafficRow bytes={data.remaining_bytes} total={data.total_bytes} />}
          </ol>
          {rows.length > previewCount && (
            <button type="button" className="traffic-more" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
              {expanded ? <><ChevronUp size={16} />Свернуть</> : <><ChevronDown size={16} />Показать ещё {rows.length - previewCount}</>}
            </button>
          )}
        </> : <p className="traffic-message">За это время агент не зарегистрировал отправку данных.</p>}
        <p className="traffic-note">
          {linux ? 'Linux · IP-пакеты с заголовками на всех интерфейсах.' : 'Windows · Отправленные данные TCP и UDP.'}
          {' '}Включена локальная сеть, кроме адресов обратной петли.
          {data.remaining_bytes > 0 && ' В итог входят и другие адреса.'}
        </p>
      </> : <p className="traffic-message" role="status">
        {notice}
        {status === 'failed' && <button type="button" className="ml-2 text-[var(--accent-text)]" onClick={() => setRefresh(n => n + 1)}>Повторить</button>}
      </p>}
    </section>
  );
}
