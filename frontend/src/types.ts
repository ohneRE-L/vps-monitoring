export type UserRole = 'Administrator' | 'Operator' | 'Viewer';

export interface AuthUser {
  id: number;
  username: string;
  role: UserRole;
}

export interface ProcessInfo {
  pid: number;
  name: string;
  cpu_percent: number;
  mem_mb: number;
  status: string;
}

export interface DiskPartition {
  free_bytes?: number;
  mountpoint: string;
  used_gb: number;
  total_gb: number;
  used_percent: number;
}

export interface TelemetryPayload {
  agent_cpu_percent?: number;
  agent_mem_mb?: number;
  buffered_samples?: number;
  dropped_samples?: number;
  mem_available_mb?: number;
  server_id?: number;
  timestamp: string;
  cpu_percent: number;
  per_core_cpu?: number[];
  load_avg_1: number;
  load_avg_5: number;
  load_avg_15: number;
  mem_used_mb: number;
  mem_total_mb: number;
  mem_percent: number;
  swap_used_mb: number;
  swap_total_mb: number;
  disk_used_gb: number;
  disk_total_gb: number;
  disk_percent: number;
  disks?: DiskPartition[];
  disk_read_mbps: number;
  disk_write_mbps: number;
  net_rx_mbps: number;
  net_tx_mbps: number;
  net_rx_packets: number;
  net_tx_packets: number;
  process_count: number;
  uptime_sec: number;
  top_processes?: ProcessInfo[];
}

export interface ServerNode {
  id: number;
  name: string;
  hostname: string;
  ip_address: string;
  os_name: string;
  os_version: string;
  uptime_sec: number;
  status: 'online' | 'warning' | 'offline';
  agent_uid: string;
  agent_ver: string;
  cpu_cores: number;
  mem_total_mb: number;
  is_connected: boolean;
  last_seen_at: string | null;
  latest?: TelemetryPayload;
}

export interface MetricPoint {
  sample_count?: number;
  last_recorded_at?: string;
  range_end?: string;
  bucket_seconds?: number;
  cpu_peak?: number;
  mem_peak?: number;
  disk_peak?: number;
  net_peak?: number;
  disk_io_peak?: number;
  load_peak?: number;
  cpu_percent: number;
  load_avg_1: number;
  mem_used_mb: number;
  mem_total_mb: number;
  mem_percent: number;
  disk_percent: number;
  disk_read_mbps: number;
  disk_write_mbps: number;
  net_rx_mbps: number;
  net_tx_mbps: number;
  process_count: number;
  recorded_at: string;
}

export interface NetworkCheck {
  id: number;
  check_type: 'icmp' | 'tcp' | 'http' | 'service';
  target: string;
  port: number;
  status: 'ok' | 'warn' | 'fail' | 'unknown';
  latency_ms: number;
  error_message: string;
  last_checked_at: string | null;
}

export interface AlertItem {
  event_count?: number;
  id: number;
  server_id: number;
  server_name: string;
  severity: 'info' | 'warning' | 'critical';
  rule_name: string;
  message: string;
  metric_value: number;
  threshold_value: number;
  status: 'active' | 'acknowledged' | 'resolved';
  created_at: string;
}

export interface FileEntry {
  name: string;
  path: string;
  is_dir: boolean;
  size: number;
  mode: string;
  mod_time: string;
}

export interface FileTransferItem {
  id: number;
  source_server_id: number;
  source_server_name: string;
  target_server_id: number;
  target_server_name: string;
  source_path: string;
  target_path: string;
  entry_type?: 'file' | 'dir';
  replace_existing?: boolean;
  file_size: number;
  bytes_transferred?: number;
  sha256: string;
  mode: string;
  status: 'awaiting_approval' | 'pending' | 'transferring' | 'completed' | 'failed' | 'rejected'
    | 'cancel_requested' | 'cancel_unknown' | 'cancelled' | 'result_unknown';
  cancel_requested: boolean;
  can_cancel: boolean;
  error_message: string;
  rejection_reason?: string;
  initiated_by?: number | null;
  requested_by_name?: string;
  approved_by_name?: string;
  created_at: string;
  completed_at: string | null;
  approved_at?: string | null;
}

export interface UserItem {
  id: number;
  username: string;
  role: UserRole;
  is_active: boolean;
  last_login_at: string | null;
  created_at: string;
}

export interface AuditLogItem {
  id: number;
  username: string;
  action: string;
  target_server_id?: number | null;
  target_name: string;
  details: string;
  result: 'success' | 'denied' | 'error' | 'started' | 'unknown';
  ip_address: string;
  alert_id?: number | null;
  created_at: string;
}

export interface AuditPage {
  items: AuditLogItem[];
  total: number;
  page: number;
  page_size: number;
}

export interface AvailabilityOutage {
  id: number;
  started_at: string;
  ended_at: string | null;
  duration_sec: number;
  message: string;
}

export interface AvailabilityReport {
  days: number;
  window_start: string;
  window_end: string;
  uptime_percent: number | null;
  unknown_sec: number;
  downtime_sec: number | null;
  longest_outage_sec: number | null;
  outage_count: number;
  check_outage_count: number;
  outages: AvailabilityOutage[];
}

export interface AlertPage {
  total: number;
  items: AlertItem[];
  page: number;
  page_size: number;
}

export interface PublicConfig {
  port?: number;
  demo_accounts?: { username: string; password: string; role: UserRole }[];
}

export const statusLabels = { online: 'В норме', warning: 'Предупреждение', offline: 'Нет связи' };
export const roleLabels = { Administrator: 'Администратор', Operator: 'Оператор', Viewer: 'Наблюдатель' };
